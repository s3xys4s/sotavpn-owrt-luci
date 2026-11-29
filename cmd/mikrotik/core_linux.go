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

func prepareRAMCore(ctx context.Context, mount string) (coreupdate.Prepared, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(mount, &fs); err != nil || fs.Type != 0x01021994 || fs.Flags&mountNoExec != 0 {
		return coreupdate.Prepared{}, errors.New("executable tmpfs required at " + mount)
	}
	// Per-request timeouts handle stalls. A progressing cold download may take
	// longer than a fixed startup deadline on a bandwidth-limited router.
	return coreupdate.Fetch(ctx, runtime.GOARCH, mount)
}

func waitForCore(ctx context.Context) (coreupdate.Prepared, error) {
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		writeState("core-status", "downloading and verifying")
		candidate, err := prepareRAMCore(ctx, updateMount)
		if err == nil {
			file, err := os.Stat(candidate.Path)
			if err != nil {
				return coreupdate.Prepared{}, err
			}
			writeState("core-status", fmt.Sprintf("RAM %s %s (%d bytes)", candidate.Release.Version, candidate.Release.Runtime, file.Size()))
			return candidate, nil
		}
		writeState("core-status", "retrying: "+err.Error())
		if err := sleep(ctx, backoff); err != nil {
			break
		}
		backoff = min(2*time.Minute, backoff*2)
	}
	return coreupdate.Prepared{}, ctx.Err()
}
