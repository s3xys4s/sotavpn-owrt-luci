package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sota-gateway/internal/coreupdate"
	"sync/atomic"
	"testing"
	"time"
)

func TestAutomaticCoreSchedule(t *testing.T) {
	saved := prepareCore
	t.Cleanup(func() { prepareCore = saved })
	var requests atomic.Int32
	prepareCore = func(context.Context, string, string, string) (coreupdate.Prepared, error) {
		requests.Add(1)
		return coreupdate.Prepared{}, errors.New("offline")
	}
	dir := t.TempDir()
	a := app{router: &routerControl{}, file: filepath.Join(dir, "settings.json")}
	wait := func(want int32) {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
			a.mu.Lock()
			running := a.router.update.Running
			a.mu.Unlock()
			if !running && requests.Load() == want {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("expected %d metadata requests, got %d", want, requests.Load())
	}
	a.checkAutoCore(time.Now())
	wait(0)
	set := func(enabled bool) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if _, err := a.setAutoCore(&enabled); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	wait(1)
	b, err := os.ReadFile(filepath.Join(dir, "core-auto-update"))
	if err != nil || string(b) != "1\n" {
		t.Fatal("preference not persisted", err)
	}
	next := a.router.nextCoreCheck
	if time.Until(next) < 59*time.Minute || time.Until(next) > time.Hour {
		t.Fatal("wrong retry interval")
	}
	a.checkAutoCore(next.Add(-time.Minute))
	wait(1)
	a.checkAutoCore(next.Add(time.Minute))
	wait(2)
	set(false)
	if _, err := os.Stat(filepath.Join(dir, "core-auto-update")); !os.IsNotExist(err) {
		t.Fatal("preference still enabled")
	}
	a.checkAutoCore(next.Add(48 * time.Hour))
	wait(2)
}

func TestIdempotentCoreRequest(t *testing.T) {
	a := app{router: &routerControl{update: coreUpdateReport{Running: true}}}
	result, err := a.startCoreUpdate()
	if err != nil || !result.(coreUpdateReport).Running {
		t.Fatal("failed to coalesce running update")
	}
}
