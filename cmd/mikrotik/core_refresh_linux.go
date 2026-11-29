package main

import (
	"context"
	"log"
	"os"
	"time"

	"sota-gateway/internal/coreupdate"
)

type connectTunnel func(context.Context, string, func()) error

type tunnelWorker struct {
	cancel context.CancelFunc
	done   <-chan struct{}
	first  <-chan error // nil once the first attempt has installed the TUN route
}

func (w tunnelWorker) stop() {
	w.cancel()
	<-w.done
}

func startTunnel(ctx context.Context, path string, connect connectTunnel) tunnelWorker {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	first := make(chan error, 1)
	go func() {
		defer close(done)
		reported := false
		report := func(err error) {
			if !reported {
				first <- err
				reported = true
			}
		}
		delay := time.Second
		for ctx.Err() == nil {
			started := time.Now()
			err := connect(ctx, path, func() { report(nil) })
			report(err)
			if ctx.Err() != nil {
				break
			}
			log.Printf("reconnecting: %v", err)
			if time.Since(started) > time.Minute {
				delay = time.Second
			}
			_ = sleep(ctx, delay)
			delay = min(30*time.Second, delay*2)
		}
	}()
	return tunnelWorker{cancel: cancel, done: done, first: first}
}

// Only this goroutine changes the selected executable. The tunnel independently
// serves traffic and retries connections while the CDN check is in progress.
func superviseCore(ctx context.Context, current coreupdate.Prepared, ticks <-chan time.Time,
	requests <-chan string, check func(context.Context, coreupdate.Release, string) (coreupdate.Prepared, error),
	connect connectTunnel, state func(string, string)) {
	start := func(c coreupdate.Prepared) tunnelWorker {
		state("core-status", describeCore(c))
		return startTunnel(ctx, c.Path, func(ctx context.Context, path string, ready func()) error {
			return connect(ctx, path, func() { publishRunningCore(c, state); ready() })
		})
	}
	worker := start(current)
	defer func() {
		worker.stop()
		os.Remove(current.Path)
	}()
	for {
		action := "update-core"
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		case action = <-requests:
		}
		record := func(message string) {
			state("core-update", time.Now().UTC().Format(time.RFC3339)+" "+message)
		}
		next, err := check(ctx, current.Release, action)
		if err != nil {
			record("check failed: " + err.Error())
			continue
		}
		route := ""
		if next.ViaVPN {
			route = " via Sota VPN"
		}
		if next.Path == "" {
			current.Release = next.Release // the vendor may repackage the same binary
			state("core-status", describeCore(current))
			publishRunningCore(current, state)
			record("up to date: " + current.Release.Version + route)
			continue
		}
		if ctx.Err() != nil {
			os.Remove(next.Path)
			return
		}
		worker.stop() // finish the old provider session before starting its replacement
		previous := current
		current = next
		worker = start(current)
		select {
		case <-ctx.Done():
			os.Remove(previous.Path)
			return
		case err = <-worker.first:
		}
		if err != nil {
			worker.stop()
			os.Remove(current.Path)
			current = previous
			worker = start(current)
			record("restored " + current.Release.Version + " after " + next.Release.Version + " failed: " + err.Error())
			continue
		}
		os.Remove(previous.Path)
		record("updated to " + current.Release.Version + route)
	}
}
