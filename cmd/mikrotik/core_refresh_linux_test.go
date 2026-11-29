package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sota-gateway/internal/coreupdate"
)

func TestDailyCoreRefresh(t *testing.T) {
	dir := t.TempDir()
	image := func(version string) coreupdate.Prepared {
		path := filepath.Join(dir, version)
		if err := os.WriteFile(path, []byte(version), 0600); err != nil {
			t.Fatal(err)
		}
		return coreupdate.Prepared{Path: path, Release: coreupdate.Release{Version: version}}
	}
	first, broken, good := image("v1"), image("v2"), image("v3")
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	checks := make(chan time.Time)
	logs := make(chan string, 8)
	starts := make(chan string, 8)
	connect := func(ctx context.Context, path string, ready func()) error {
		starts <- filepath.Base(path)
		if path == broken.Path {
			return errors.New("TUN failed")
		}
		ready()
		<-ctx.Done()
		return ctx.Err()
	}
	count := 0
	check := func(_ context.Context, current coreupdate.Release, _ string) (coreupdate.Prepared, error) {
		count++
		if current.Version != first.Release.Version {
			t.Errorf("unexpected current version %s", current.Version)
		}
		switch count {
		case 1:
			return coreupdate.Prepared{Release: current}, nil
		case 2:
			return coreupdate.Prepared{}, errors.New("offline")
		case 3:
			return broken, nil
		default:
			return good, nil
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		superviseCore(ctx, first, checks, nil, check, connect, func(name, value string) {
			if name == "core-update" {
				logs <- value
			}
		})
	}()
	expect := func(ch <-chan string, want string) {
		t.Helper()
		select {
		case got := <-ch:
			if !strings.Contains(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %q", want)
		}
	}
	expect(starts, "v1")
	for _, msg := range []string{"up to date: v1", "check failed: offline", "restored v1", "updated to v3"} {
		select {
		case checks <- time.Now():
		case <-ctx.Done():
			t.Fatal("supervisor did not check")
		}
		expect(logs, msg)
		switch msg {
		case "restored v1":
			expect(starts, "v2")
			expect(starts, "v1")
		case "updated to v3":
			expect(starts, "v3")
		default:
			select {
			case v := <-starts:
				t.Fatalf("unexpected reconnect to %s", v)
			default:
			}
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != "v3" {
		t.Fatal("stale image after update", files, err)
	}
	stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop did not terminate supervisor")
	}
	files, err = os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("image survived Stop", files, err)
	}
}

func TestStopDuringCoreDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	downloading := make(chan struct{})
	ticks := make(chan time.Time, 1)
	done := make(chan struct{})
	path := filepath.Join(t.TempDir(), "current")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(done)
		superviseCore(ctx, coreupdate.Prepared{Path: path}, ticks, nil,
			func(ctx context.Context, _ coreupdate.Release, _ string) (coreupdate.Prepared, error) {
				close(downloading)
				<-ctx.Done()
				return coreupdate.Prepared{}, ctx.Err()
			}, func(ctx context.Context, _ string, ready func()) error {
				ready()
				close(started)
				<-ctx.Done()
				return ctx.Err()
			}, func(string, string) {})
	}()
	timer := time.After(3 * time.Second)
	select {
	case <-started:
	case <-timer:
		t.Fatal("tunnel did not start")
	}
	ticks <- time.Now()
	select {
	case <-downloading:
	case <-timer:
		t.Fatal("check did not start")
	}
	cancel()
	select {
	case <-done:
	case <-timer:
		t.Fatal("download or tunnel survived Stop")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("expected Stop to release the RAM executable", err)
	}
}
