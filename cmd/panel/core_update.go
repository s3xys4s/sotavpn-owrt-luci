package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"strings"
	"time"

	"sota-gateway/internal/core"
)

const coreCDN = "https://sotacdn.net/releases/sota-connect/latest/sota-connect-linux-arm64.deb"
const coreExecutable = "/usr/libexec/sota/kittend"
const pendingCoreFile = "/var/run/sota/pending-core"
const maxDeb = 128 << 20

//go:embed core-release.json
var bundledRelease []byte

type coreRelease struct {
	CoreMD5     string   `json:"core_md5,omitempty"`
	Version     string   `json:"version"`
	Build       int      `json:"build"`
	Runtime     string   `json:"runtime"`
	PackageHash string   `json:"package_sha256"`
	CoreHash    string   `json:"core_sha256"`
	From        []string `json:"upgrade_from"`
}
type coreUpdateReport struct {
	Running bool   `json:"running"`
	Message string `json:"message,omitempty"`
}

var updateClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func updateGET(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := updateClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func validDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}

func parseCoreRelease(data []byte) (coreRelease, error) {
	var c coreRelease
	err := json.Unmarshal(data, &c)
	if err != nil || c.Build <= 0 || c.Version == "" || c.Runtime == "" || !validDigest(c.PackageHash) || !validDigest(c.CoreHash) || len(c.From) == 0 {
		return c, errors.New("Некорректный каталог обновлений ядра")
	}
	for _, h := range c.From {
		if !validDigest(h) {
			return c, errors.New("Некорректный каталог обновлений ядра")
		}
	}
	return c, nil
}

func hashFile(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	_, e = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), e
}

func downloadCorePackage(ctx context.Context, path string, c coreRelease) error {
	body, err := updateGET(ctx, coreCDN)
	if err != nil {
		return errors.New("Не удалось скачать пакет с сайта Sota")
	}
	defer body.Close()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, maxDeb+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if n > maxDeb || c.PackageHash != "" && hex.EncodeToString(h.Sum(nil)) != c.PackageHash {
		return errors.New("Версия на сайте Sota отличается от проверенной сборки")
	}
	return nil
}

// The reviewed Debian package consists of ar members. Only this regular file
// from data.tar.gz is copied. No package scripts or archive paths are executed.
func extractCore(deb io.Reader, out io.Writer, expected string) error {
	bad := errors.New("Некорректный пакет ядра")
	var magic [8]byte
	if _, e := io.ReadFull(deb, magic[:]); e != nil || string(magic[:]) != "!<arch>\n" {
		return bad
	}
	for {
		name, n, e := readDebHeader(deb)
		if e != nil {
			return bad
		}
		if name != "data.tar.gz" {
			if _, e = io.CopyN(io.Discard, deb, n+n%2); e != nil {
				return bad
			}
			continue
		}
		g, e := gzip.NewReader(io.LimitReader(deb, n))
		if e != nil {
			return bad
		}
		defer g.Close()
		tr := tar.NewReader(io.LimitReader(g, 320<<20))
		for {
			f, e := tr.Next()
			if e != nil {
				return bad
			}
			if strings.TrimPrefix(f.Name, "./") != "usr/libexec/sota-connect/kittend" {
				continue
			}
			if f.Typeflag != tar.TypeReg || f.Size <= 0 || f.Size > 96<<20 {
				return bad
			}
			h := sha256.New()
			if _, e = io.CopyN(io.MultiWriter(out, h), tr, f.Size); e != nil {
				return e
			}
			if expected != "" && hex.EncodeToString(h.Sum(nil)) != expected {
				return errors.New("Контрольная сумма ядра не совпадает")
			}
			return nil
		}
	}
}

func probeCore(ctx context.Context, path, dir string, c *coreRelease) error {
	if err := verifyCoreELF(path); err != nil {
		return err
	}
	sock := filepath.Join(dir, "probe.sock")
	cmd := exec.CommandContext(ctx, path, "--endpoint", sock, "--state-dir", dir)
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	adapter := core.Adapter{Endpoint: sock}
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		st, err := adapter.Status()
		if err == nil && st.State != nil && *st.State == 0 && strings.HasPrefix(st.Version, "kittencore/") && len(st.Version) < 256 &&
			(c.Runtime == "" || c.Runtime == st.Version) {
			c.Runtime = st.Version
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("Новое ядро не подтвердило совместимость IPC")
}

// Version strings can be reused by two upstream builds. Compare the running
// process with the installed executable before recording activation.
func runningInstalledCore() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "ubus", "call", "service", "list", `{"name":"sota"}`).Output()
	var services map[string]struct {
		Instances map[string]struct {
			PID int `json:"pid"`
		} `json:"instances"`
	}
	if err != nil || json.Unmarshal(data, &services) != nil {
		return false
	}
	pid := services["sota"].Instances["core"].PID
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
	if ok && validDigest(digest) && runtime != "" {
		current, err := hashFile(coreExecutable)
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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c, err := siteRelease(ctx)
	if err != nil {
		return "", err
	}
	baseline, err := parseCoreRelease(bundledRelease)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(filepath.Dir(coreExecutable), ".core-update")
	old, installedMD5, err := fileDigests(coreExecutable)
	if err != nil {
		return "", err
	}
	var installed coreRelease
	switch {
	case old == baseline.CoreHash:
		installed = baseline
		var known coreRelease
		if b, e := os.ReadFile(filepath.Join(dest, old+".json")); e == nil && json.Unmarshal(b, &known) == nil && known.CoreHash == old && known.Build > installed.Build {
			installed = known
		}
	case slices.Contains(baseline.From, old): // Reproducible engine bundled with the gateway.
	default:
		data, e := os.ReadFile(filepath.Join(dest, old+".json"))
		if e != nil || json.Unmarshal(data, &installed) != nil || installed.CoreHash != old || installed.Build <= 0 || installed.Runtime == "" {
			return "", errors.New("Каталог не разрешает замену установленного ядра")
		}
	}
	if c.Build < baseline.Build || c.Build < installed.Build || c.Build == baseline.Build && c.Version != baseline.Version {
		return "", errors.New("Сайт предлагает более старую или другую сборку")
	}
	if c.Build == baseline.Build {
		c.PackageHash = baseline.PackageHash
		c.CoreHash = baseline.CoreHash
		c.Runtime = baseline.Runtime
	}
	if c.Build == installed.Build && (c.Version != installed.Version || c.CoreMD5 != installedMD5) {
		return "", errors.New("Сайт предлагает более старую или другую сборку")
	}
	if c.CoreMD5 == installedMD5 && installed.Runtime != "" {
		if c.CoreHash != "" && c.CoreHash != old {
			return "", errors.New("Контрольная сумма ядра не совпадает")
		}
		c.CoreHash = old
		c.Runtime = installed.Runtime
		if c.Build > installed.Build {
			if err := rememberCore(dest, c); err != nil {
				return "", err
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.finishCore(c)
	}
	dir, err := os.MkdirTemp("/tmp", "sota-update-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	pkg := filepath.Join(dir, "sota.deb")
	if err := downloadCorePackage(ctx, pkg, c); err != nil {
		return "", err
	}
	f, err := os.Open(pkg)
	if err != nil {
		return "", err
	}
	defer f.Close()
	actual, err := readSiteMetadata(io.LimitReader(f, metadataLimit))
	if err != nil || actual.Version != c.Version || actual.CoreMD5 != c.CoreMD5 {
		return "", errSiteMetadata
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	// Same filesystem as the installed binary, allowing an atomic rename.
	if err := os.MkdirAll(dest, 0700); err != nil {
		return "", err
	}
	name := filepath.Join(dest, "next")
	stage, err := os.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer os.Remove(name)
	err = extractCore(f, stage, c.CoreHash)
	if err == nil {
		err = stage.Chmod(0755)
	}
	if err == nil {
		err = stage.Sync()
	}
	if err = errors.Join(err, stage.Close()); err != nil {
		return "", err
	}
	digest, md, err := fileDigests(name)
	if err != nil {
		return "", err
	}
	if md != c.CoreMD5 || c.CoreHash != "" && c.CoreHash != digest {
		return "", errors.New("Контрольная сумма ядра не совпадает")
	}
	c.CoreHash = digest
	if err := probeCore(ctx, name, dir, &c); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if current, e := hashFile(coreExecutable); e != nil || current != old {
		return "", errors.New("Установленное ядро изменилось во время обновления")
	}
	if err := rememberCore(dest, c); err != nil {
		return "", err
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
func rememberCore(dir string, c coreRelease) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return atomicFile(filepath.Join(dir, c.CoreHash+".json"), b)
}

func (a *app) finishCore(c coreRelease) (string, error) {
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
