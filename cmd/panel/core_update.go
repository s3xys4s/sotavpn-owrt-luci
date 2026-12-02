package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sota-gateway/internal/core"
	"sota-gateway/internal/coreupdate"
	"strings"
	"time"
)

const coreExecutable = routeRuntime + "kittend"
const ramUpdateDir = routeRuntime + ".core-update"
const pendingCoreFile = routeRuntime + "pending-core"

type coreUpdateReport struct {
	Running bool   `json:"running"`
	Message string `json:"message,omitempty"`
}

var prepareCore = func(ctx context.Context, exe, dest, scratch string) (coreupdate.Prepared, error) {
	if err := coreupdate.CheckRAM(dest); err != nil {
		return coreupdate.Prepared{}, err
	}
	return coreupdate.Prepare(ctx, exe, dest, scratch)
}

// Version strings can be reused by two upstream builds. Compare the running
// process with the installed executable before recording activation.
func runningInstalledCore() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var pid int
	if entwareBuild {
		f, err := os.ReadFile(routeRuntime + "core.pid")
		if err != nil {
			return false
		}
		if _, err := fmt.Sscan(string(f), &pid); err != nil {
			return false
		}
	} else {
		data, err := exec.CommandContext(ctx, "ubus", "call", "service", "list", `{"name":"sota"}`).Output()
		var services map[string]struct {
			Instances map[string]struct {
				PID int `json:"pid"`
			} `json:"instances"`
		}
		if err != nil || json.Unmarshal(data, &services) != nil {
			return false
		}
		pid = services["sota"].Instances["core"].PID
	}
	if pid <= 1 {
		return false
	}
	live, err := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return false
	}
	installed, err := os.Stat(coreExecutable)
	return err == nil && os.SameFile(live, installed)
}

func waitCore(adapter core.Adapter, runtime string) error {
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		st, e := adapter.Status()
		if e == nil && (runtime == "" || st.Version == runtime) && st.State != nil && runningInstalledCore() {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("Новое ядро не подтвердило совместимость IPC")
}

// The marker lives in tmpfs. A controller respawn must preserve a deferred
// activation. After a router reboot procd naturally starts the installed file.
func (r *routerControl) loadPendingCore() {
	data, err := os.ReadFile(pendingCoreFile)
	if err != nil {
		return
	}
	digest, runtime, ok := strings.Cut(string(data), "\n")
	if ok && coreupdate.ValidDigest(digest) && runtime != "" {
		current, err := coreupdate.HashFile(coreExecutable)
		if err == nil && current == digest {
			r.pendingCore = runtime
			return
		}
	}
	_ = os.Remove(pendingCoreFile)
}

func signalCore() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if entwareBuild {
		return exec.CommandContext(ctx, serviceTool, "signal-core").Run()
	}
	return exec.CommandContext(ctx, "ubus", "call", "service", "signal", `{"name":"sota","instance":"core","signal":15}`).Run()
}

func (r *routerControl) activateCore() error {
	if r.pendingCore == "" {
		return nil
	}
	st, err := r.core.Status()
	if err != nil {
		return err
	}
	if st.Version != r.pendingCore || !runningInstalledCore() {
		if err := signalCore(); err != nil {
			return err
		}
		if err := waitCore(r.core, r.pendingCore); err != nil {
			return err
		}
	}
	r.pendingCore = ""
	_ = os.Remove(pendingCoreFile)
	return nil
}

func (r *routerControl) activateOnConnect() error {
	if r.pendingCore == "" {
		return nil
	}
	backup := filepath.Join(filepath.Dir(coreExecutable), ".core-update", "previous")
	if err := r.activateCore(); err != nil {
		if e := os.Rename(backup, coreExecutable); e != nil {
			return errors.Join(err, e)
		}
		r.pendingCore = ""
		_ = os.Remove(pendingCoreFile)
		if e := signalCore(); e != nil {
			return errors.Join(err, e)
		}
		if e := waitCore(r.core, ""); e != nil {
			return errors.Join(err, e)
		}
		r.update.Message = "Восстановлено предыдущее ядро"
	} else {
		_ = os.Remove(backup)
	}
	return nil
}

// Caller holds app.mu only during the final activation. Downloads and the
// candidate's own hello/status probe leave the live core available.
func (a *app) installCore() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	dest := filepath.Join(filepath.Dir(coreExecutable), ".core-update")
	candidate, err := coreupdate.ViaWANThenVPN(ctx, func(attempt context.Context) (coreupdate.Prepared, error) {
		return prepareCore(attempt, coreExecutable, dest, dest)
	})
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	msg, err := a.applyPrepared(candidate)
	if err == nil && candidate.ViaVPN {
		msg += " (через Sota VPN)"
	}
	return msg, err
}

func (a *app) applyPrepared(candidate coreupdate.Prepared) (string, error) {
	dest := ramUpdateDir
	name, c, old := candidate.Path, candidate.Release, candidate.Previous
	if name != "" {
		defer os.Remove(name)
	}
	if current, e := coreupdate.HashFile(coreExecutable); e != nil || current != old {
		return "", errors.New("Установленное ядро изменилось во время обновления")
	}
	if candidate.Remember {
		if err := rememberCore(dest, c); err != nil {
			return "", err
		}
	}
	if name == "" {
		return a.finishCore(c)
	}
	previous, err := a.router.core.Status()
	if err != nil || previous.Version == "" {
		return "", core.ErrIPC
	}
	backup := filepath.Join(dest, "previous")
	if err := os.Remove(backup); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := os.Link(coreExecutable, backup); err != nil {
		return "", err
	}
	if err := os.Rename(name, coreExecutable); err != nil {
		_ = os.Remove(backup)
		return "", err
	}
	msg, err := a.finishCore(c)
	if err != nil {
		if restore := os.Rename(backup, coreExecutable); restore != nil {
			return "", errors.Join(err, restore)
		}
		a.router.pendingCore = ""
		_ = os.Remove(pendingCoreFile)
		// A deferred update never signals an active tunnel.
		if previous.State != nil && *previous.State == 0 && !a.wantsTunnel() {
			if live, e := a.router.core.Status(); e != nil || live.Version != previous.Version || !runningInstalledCore() {
				if e := signalCore(); e != nil {
					return "", errors.Join(err, e)
				}
				return "", errors.Join(err, waitCore(a.router.core, previous.Version))
			}
		}
		return "", err
	}
	if a.router.pendingCore == "" {
		_ = os.Remove(backup)
	}
	return msg, nil
}

// Key metadata by the installed executable's digest. A power loss on either
// side of the rename leaves metadata for the binary that survived.
func rememberCore(dir string, c coreupdate.Release) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return atomicFile(filepath.Join(dir, c.CoreHash+".json"), b)
}

func (a *app) finishCore(c coreupdate.Release) (string, error) {
	r := a.router
	st, err := r.core.Status()
	if err != nil {
		return "", err
	}
	if st.Version == c.Runtime && runningInstalledCore() {
		r.pendingCore = ""
		_ = os.Remove(pendingCoreFile)
		return "Установлено актуальное ядро", nil
	}
	if err := atomicFile(pendingCoreFile, []byte(c.CoreHash+"\n"+c.Runtime)); err != nil {
		return "", err
	}
	r.pendingCore = c.Runtime
	if st.State == nil || *st.State != 0 || a.wantsTunnel() {
		return "Ядро обновлено. Применится при следующем подключении", nil
	}
	if err = r.activateCore(); err != nil {
		return "", err
	}
	return "Установлено актуальное ядро", nil
}

func (a *app) setAutoCore(enabled *bool) (any, error) {
	if a.router == nil || enabled == nil {
		return nil, errors.New("Некорректные настройки автообновления")
	}
	r := a.router
	if *enabled == r.autoCore {
		return r.autoCore, nil
	}
	path := filepath.Join(filepath.Dir(a.file), "core-auto-update")
	var err error
	if *enabled {
		err = atomicFile(path, []byte("1\n"))
	} else {
		err = os.Remove(path)
		if os.IsNotExist(err) {
			err = nil
		}
	}
	if err != nil {
		return nil, err
	}
	r.autoCore = *enabled
	if *enabled {
		_, _ = a.startCoreUpdate()
	}
	return r.autoCore, nil
}

func (a *app) checkAutoCore(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.router.autoCore && !now.Before(a.router.nextCoreCheck) {
		_, _ = a.startCoreUpdate()
	}
}

func (a *app) runCoreUpdates(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			a.checkAutoCore(now)
		}
	}
}

func (a *app) startCoreUpdate() (any, error) {
	if a.router == nil {
		return nil, errors.New("Обновление ядра доступно в OpenWrt")
	}
	r := a.router
	if !r.update.Running {
		r.nextCoreCheck = time.Now().Add(24 * time.Hour)
		r.update = coreUpdateReport{Running: true, Message: "Проверяем обновление ядра…"}
		go func() {
			msg, err := a.installCore()
			a.mu.Lock()
			defer a.mu.Unlock()
			if err != nil {
				msg = err.Error()
				r.nextCoreCheck = time.Now().Add(time.Hour)
				a.record("error", "Обновление ядра: "+msg)
			} else {
				a.record("info", msg)
			}
			r.update = coreUpdateReport{Message: msg}
		}()
	}
	return r.update, nil
}
