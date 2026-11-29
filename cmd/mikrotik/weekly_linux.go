package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"sota-gateway/internal/coreupdate"
)

// The RouterOS scheduler copies between filesystems. These helpers can write
// only the temporary export in /import. /fallback is a read-only bind mount.
const weeklyPrefix = "/import/sota-weekly-"

type runningCore struct {
	Path    string
	Release coreupdate.Release
}

func publishRunningCore(c coreupdate.Prepared, state func(string, string)) {
	data, err := json.Marshal(runningCore{c.Path, c.Release})
	if err == nil {
		state("running-core", string(data))
	}
}

func weeklyRAM() error {
	var fs syscall.Statfs_t
	if err := syscall.Statfs("/import", &fs); err != nil {
		return err
	}
	if fs.Type != 0x01021994 {
		return errors.New("weekly export requires RouterOS tmpfs")
	}
	return nil
}

func weeklyExport() error {
	if err := weeklyRAM(); err != nil {
		return err
	}
	status, err := os.ReadFile(stateDir + "/status")
	if err != nil || strings.TrimSpace(string(status)) != "connected" {
		return os.WriteFile(weeklyPrefix+"release", []byte("idle"), 0600)
	}
	data, err := os.ReadFile(stateDir + "/running-core")
	if err != nil {
		return err
	}
	var c runningCore
	if json.Unmarshal(data, &c) != nil || filepath.Dir(c.Path) != updateMount || !coreupdate.ValidDigest(c.Release.CoreHash) {
		return errors.New("no verified engine")
	}
	f, err := os.Open(c.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.OpenFile(weeklyPrefix+"export", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		out.Close()
		if !ok {
			os.Remove(weeklyPrefix + "export")
		}
	}()
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), f)
	if err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != c.Release.CoreHash {
		return errors.New("running executable changed")
	}
	if err = os.WriteFile(weeklyPrefix+"release", []byte(c.Release.Version+"/"+c.Release.CoreHash), 0600); err != nil {
		return err
	}
	ok = true
	return nil
}

func verifyWeekly(slot string) error {
	if err := weeklyRAM(); err != nil {
		return err
	}
	if slot != "a" && slot != "b" {
		return errors.New("invalid fallback slot")
	}
	descriptor, err := os.ReadFile(weeklyPrefix + "expected")
	if err != nil {
		return err
	}
	_, hash, ok := strings.Cut(string(descriptor), "/")
	if !ok || !coreupdate.ValidDigest(hash) {
		return errors.New("invalid RAM snapshot")
	}
	digest, err := coreupdate.HashFile("/fallback/sota-weekly-" + slot)
	if err != nil || digest != hash {
		if writeErr := os.WriteFile(weeklyPrefix+"verified", []byte("invalid"), 0600); writeErr != nil {
			return writeErr
		}
		return errors.New("fallback checksum mismatch")
	}
	return os.WriteFile(weeklyPrefix+"verified", descriptor, 0600)
}

func bestFallback(ctx context.Context) coreupdate.Prepared {
	var best coreupdate.Prepared
	for _, name := range []string{"kittend", "sota-weekly-a", "sota-weekly-b"} {
		path := "/fallback/" + name
		if _, err := os.Stat(path); err != nil {
			continue
		}
		var pin coreupdate.Release
		if name != "kittend" {
			version, hash, ok := strings.Cut(os.Getenv("SOTA_WEEKLY_"+strings.ToUpper(name[len(name)-1:])), "/")
			if !ok || !coreupdate.ValidDigest(hash) {
				continue
			}
			pin = coreupdate.Release{Version: version, CoreHash: hash}
		}
		next, err := coreupdate.LoadFallback(ctx, runtime.GOARCH, updateMount, path, pin)
		if err != nil {
			writeState("core-update", "fallback rejected: "+err.Error())
			continue
		}
		if next.Release.Build > best.Release.Build {
			if best.Path != "" {
				os.Remove(best.Path)
			}
			best = next
		} else {
			os.Remove(next.Path)
		}
	}
	return best
}
