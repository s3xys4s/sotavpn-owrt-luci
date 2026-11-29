package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"

	"sota-gateway/internal/coreupdate"
)

// MS_NOEXEC from statfs(2).
const mountNoExec = 8
const updateMount = "/run/sota-core"

func prepareRAMCore(ctx context.Context, mount string, installed coreupdate.Release) (coreupdate.Prepared, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(mount, &fs); err != nil || fs.Type != 0x01021994 || fs.Flags&mountNoExec != 0 {
		return coreupdate.Prepared{}, errors.New("executable tmpfs required at " + mount)
	}
	// Per-request timeouts handle stalls. A progressing cold download may take
	// longer than a fixed startup deadline on a bandwidth-limited router.
	return coreupdate.ViaWANThenVPN(ctx, func(attempt context.Context) (coreupdate.Prepared, error) {
		return coreupdate.Fetch(attempt, runtime.GOARCH, mount, installed)
	})
}

func waitForCore(ctx context.Context, requests <-chan string) (coreupdate.Prepared, error) {
	var sf syscall.Statfs_t
	if err := syscall.Statfs(updateMount, &sf); err != nil || sf.Type != 0x01021994 || sf.Flags&mountNoExec != 0 {
		return coreupdate.Prepared{}, errors.New("executable tmpfs required for engine")
	}
	if fallback := bestFallback(ctx); fallback.Path != "" {
		fallback.FromFallback = true
		writeState("core-update", "started from local fallback")
		return fallback, nil
	}
	type result struct {
		core coreupdate.Prepared
		err  error
	}
	backoff := 5 * time.Second
	action := "update-core"
	for ctx.Err() == nil {
		writeState("core-status", "downloading and verifying")
		op, cancel := context.WithCancel(ctx)
		resultCh := make(chan result, 1)
		go func(action string) {
			var p coreupdate.Prepared
			var err error
			if action == "import-core" {
				p, err = importDeb(op)
			} else {
				p, err = prepareRAMCore(op, updateMount, coreupdate.Release{})
			}
			resultCh <- result{p, err}
		}(action)
		select {
		case action = <-requests:
			cancel()
			r := <-resultCh
			if r.core.Path != "" {
				os.Remove(r.core.Path)
			}
			continue
		case <-ctx.Done():
			cancel()
			r := <-resultCh
			if r.core.Path != "" {
				os.Remove(r.core.Path)
			}
			return coreupdate.Prepared{}, ctx.Err()
		case r := <-resultCh:
			cancel()
			if r.err == nil {
				return r.core, nil
			}
			writeState("core-status", "retrying: "+r.err.Error())
		}
		select {
		case <-ctx.Done():
			return coreupdate.Prepared{}, ctx.Err()
		case action = <-requests:
		case <-time.After(backoff):
			action = "update-core"
		}
		backoff = min(2*time.Minute, backoff*2)
	}
	return coreupdate.Prepared{}, ctx.Err()
}

func describeCore(c coreupdate.Prepared) string {
	description := fmt.Sprintf("RAM %s %s", c.Release.Version, c.Release.Runtime)
	if file, err := os.Stat(c.Path); err == nil {
		description += fmt.Sprintf(" (%d bytes)", file.Size())
	}
	return description
}
