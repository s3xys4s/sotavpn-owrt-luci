package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"
)

type refreshReport struct {
	Running bool   `json:"running"`
	Checked int    `json:"checked"`
	Failed  int    `json:"failed"`
	Error   string `json:"error,omitempty"`
}

func (r *routerControl) scheduleRefresh(minutes int) {
	// Callers hold app.mu. Coalesce successive edits to the interval.
	select {
	case <-r.schedule:
	default:
	}
	r.schedule <- time.Duration(minutes) * time.Minute
}

func (a *app) runListRefresh(ctx context.Context) {
	// Fetch custom URLs missing after a cold boot immediately. Retrying one
	// unavailable URL must not shorten the interval for healthy sources.
	fullAt := time.Now().Add(time.Minute)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		manual := false
		select {
		case <-ctx.Done():
			return
		case delay := <-a.router.schedule:
			fullAt = time.Now().Add(delay)
			timer.Reset(0)
			continue
		case <-a.router.manualRefresh:
			manual = true
		case <-timer.C:
		}
		pendingOnly := !manual && time.Now().Before(fullAt)
		var report refreshReport
		interval, pending := a.refreshLists(ctx, pendingOnly, &report)
		if manual {
			a.mu.Lock()
			a.router.lastRefresh = report
			a.mu.Unlock()
		}
		if !pendingOnly {
			fullAt = time.Now().Add(interval)
		}
		delay := time.Until(fullAt)
		if pending {
			delay = min(delay, time.Minute)
		}
		timer.Reset(delay)
	}
}

// A failed source keeps its last valid copy while other sources can advance.
func refreshSources(ctx context.Context, client *http.Client, old []sourceList, pendingOnly bool) ([]sourceList, []error) {
	next := slices.Clone(old)
	total := 0
	for _, list := range old {
		total += len(list.Text)
	}
	var failures []error
	for i, list := range old {
		if pendingOnly && !list.pending {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		body, err := downloadList(ctx, client, list.URL)
		size := total - len(list.Text) + len(body)
		if err == nil && size > maxURLTotal {
			err = fmt.Errorf("Общий размер загруженных списков превышает 10 МиБ")
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("Список %d: %w", i+1, err))
			continue
		}
		next[i].Text = body
		next[i].pending = false
		total = size
	}
	return next, failures
}

func (a *app) refreshLists(ctx context.Context, pendingOnly bool, report *refreshReport) (time.Duration, bool) {
	a.mu.Lock()
	snapshot, err := getNetwork()
	if err != nil {
		a.record("warn", "Автообновление списков: "+err.Error())
	}
	a.mu.Unlock()
	if err != nil {
		report.Error = err.Error()
		return time.Minute, true
	}
	delay := time.Duration(snapshot.RefreshMinutes) * time.Minute
	if len(snapshot.document.Lists)+len(snapshot.document.Exceptions.Lists) == 0 {
		return delay, false
	}

	// Downloads run outside the RPC lock so even an offline host cannot block
	// status or edits. Discard the result if the configuration changed meanwhile.
	lists, failures := refreshSources(ctx, listClient, snapshot.document.Lists, pendingOnly)
	exclusions, exFailures := refreshSources(ctx, listClient, snapshot.document.Exceptions.Lists, pendingOnly)
	report.Checked = len(lists) + len(exclusions)
	report.Failed = len(failures) + len(exFailures)
	if ctx.Err() != nil {
		return delay, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	current, err := getNetwork()
	if err != nil {
		a.record("warn", "Автообновление списков: "+err.Error())
		report.Error = err.Error()
		return time.Minute, true
	}
	if current.Revision != snapshot.Revision || current.storedHash != snapshot.storedHash {
		report.Error = "Настройки изменились во время обновления"
		return time.Duration(current.RefreshMinutes) * time.Minute, true
	}
	for _, failure := range failures {
		a.record("warn", "Автообновление списков: "+failure.Error())
	}
	for _, failure := range exFailures {
		a.record("warn", "Автообновление списков: Исключения: "+failure.Error())
	}
	if !slices.Equal(lists, current.document.Lists) || !slices.Equal(exclusions, current.document.Exceptions.Lists) {
		next := current.document
		next.Lists = lists
		next.Exceptions.Lists = exclusions
		var apply func() error
		if current.Enabled {
			apply = applyNetwork
		}
		if err := applyRouteCache(cachePath(current.storedHash), current.document, next, apply); err != nil {
			a.record("error", "Автообновление списков: "+err.Error())
			report.Error = err.Error()
			return delay, true
		} else {
			a.record("info", "Списки по ссылкам обновлены")
		}
	}
	missing := func(list sourceList) bool { return list.pending }
	return delay, slices.ContainsFunc(lists, missing) || slices.ContainsFunc(exclusions, missing)
}
