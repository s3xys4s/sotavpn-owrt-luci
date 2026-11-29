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
	return coreupdate.Fetch(ctx, runtime.GOARCH, mount, installed)
}

func waitForCore(ctx context.Context) (coreupdate.Prepared, error) {
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		writeState("core-status", "downloading and verifying")
		candidate, err := prepareRAMCore(ctx, updateMount, coreupdate.Release{})
		if err == nil {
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

func describeCore(c coreupdate.Prepared) string {
	description := fmt.Sprintf("RAM %s %s", c.Release.Version, c.Release.Runtime)
	if file, err := os.Stat(c.Path); err == nil {
		description += fmt.Sprintf(" (%d bytes)", file.Size())
	}
	return description
}
