package coreupdate

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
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

const x64CDN = "https://sotacdn.net/releases/sota-connect/latest/sota-connect-linux-x64.deb"

type source struct {
	url, arch string
	machine   elf.Machine
	catalog   []byte
}

var arm64 = source{coreCDN, "arm64", elf.EM_AARCH64, bundledRelease}

//go:embed core-release-amd64.json
var x64Release []byte

const maxDeb = 128 << 20

//go:embed core-release.json
var bundledRelease []byte

type Release struct {
	CoreMD5     string   `json:"core_md5,omitempty"`
	Version     string   `json:"version"`
	Build       int      `json:"build"`
	Runtime     string   `json:"runtime"`
	PackageHash string   `json:"package_sha256"`
	CoreHash    string   `json:"core_sha256"`
	From        []string `json:"upgrade_from"`
}

var updateClient = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, DisableCompression: true, TLSHandshakeTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func ValidDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}

func parseCoreRelease(data []byte) (Release, error) {
	var c Release
	err := json.Unmarshal(data, &c)
	if err != nil || c.Build <= 0 || c.Version == "" || c.Runtime == "" || !ValidDigest(c.PackageHash) || !ValidDigest(c.CoreHash) || len(c.From) == 0 {
		return c, errors.New("Некорректный каталог обновлений ядра")
	}
	for _, h := range c.From {
		if !ValidDigest(h) {
			return c, errors.New("Некорректный каталог обновлений ядра")
		}
	}
	return c, nil
}

func HashFile(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	_, e = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), e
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

func (src source) probeCore(ctx context.Context, path, dir string, c *Release) error {
	if err := src.verifyCoreELF(path); err != nil {
		return err
	}
	sock := filepath.Join(dir, "probe.sock")
	cmd := exec.CommandContext(ctx, path, "--endpoint", sock, "--state-dir", dir)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=" + dir, "TMPDIR=" + dir}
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
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return errors.New("Новое ядро не подтвердило совместимость IPC")
}

// Prepared describes the checked release. The caller owns Path when a new executable was staged.
type Prepared struct {
	Release        Release
	Previous, Path string
	FromFallback   bool
	ViaVPN         bool
	Remember       bool
}

// Prepare downloads into scratch and stages the verified executable on the destination filesystem.
func Prepare(ctx context.Context, executable, dest, scratch string) (Prepared, error) {
	return arm64.prepare(ctx, executable, dest, scratch, Release{})
}

// Fetch checks the native container release against its last verified in-memory
// release (zero on cold start). An empty result path means the binary is current.
func Fetch(ctx context.Context, arch, dir string, installed Release) (Prepared, error) {
	src, err := nativeSource(arch)
	if err != nil {
		return Prepared{}, err
	}
	return src.prepare(ctx, "", dir, dir, installed)
}

func (src source) prepare(ctx context.Context, executable, dest, scratch string, installed Release) (result Prepared, err error) {
	metadata, cancel := context.WithTimeout(ctx, 15*time.Second)
	c, err := src.siteRelease(metadata)
	cancel()
	if err != nil {
		return Prepared{}, err
	}
	baseline, err := parseCoreRelease(src.catalog)
	if err != nil {
		return Prepared{}, err
	}
	old, installedMD5 := installed.CoreHash, installed.CoreMD5
	if executable != "" {
		old, installedMD5, err = fileDigests(executable)
		if err != nil {
			return Prepared{}, err
		}
		switch {
		case old == baseline.CoreHash:
			installed = baseline
			var known Release
			if b, e := os.ReadFile(filepath.Join(dest, old+".json")); e == nil && json.Unmarshal(b, &known) == nil && known.CoreHash == old && known.Build > installed.Build {
				installed = known
			}
		case slices.Contains(baseline.From, old): // Reproducible engine bundled with the gateway.
		default:
			data, e := os.ReadFile(filepath.Join(dest, old+".json"))
			if e != nil || json.Unmarshal(data, &installed) != nil || installed.CoreHash != old || installed.Build <= 0 || installed.Runtime == "" {
				return Prepared{}, errors.New("Каталог не разрешает замену установленного ядра")
			}
		}
	}
	if c.Build < baseline.Build || c.Build < installed.Build || c.Build == baseline.Build && c.Version != baseline.Version {
		return Prepared{}, errors.New("Сайт предлагает более старую или другую сборку")
	}
	if c.Build == baseline.Build {
		c.PackageHash = baseline.PackageHash
		c.CoreHash = baseline.CoreHash
		c.Runtime = baseline.Runtime
	}
	if c.Build == installed.Build && (c.Version != installed.Version || c.CoreMD5 != installedMD5) {
		return Prepared{}, errors.New("Сайт предлагает более старую или другую сборку")
	}
	if c.CoreMD5 == installedMD5 && installed.Runtime != "" {
		if c.CoreHash != "" && c.CoreHash != old {
			return Prepared{}, errors.New("Контрольная сумма ядра не совпадает")
		}
		c.CoreHash = old
		c.Runtime = installed.Runtime
		return Prepared{Release: c, Previous: old, Remember: c.Build > installed.Build}, nil
	}
	if src.arch == "arm64" && c.Build == arm2228.Build {
		if c.Version != arm2228.Version {
			return Prepared{}, errSiteMetadata
		}
		c.PackageHash, c.CoreHash, c.Runtime = arm2228.PackageHash, arm2228.CoreHash, arm2228.Runtime
	}
	dir, err := os.MkdirTemp(scratch, "sota-update-")
	if err != nil {
		return Prepared{}, err
	}
	defer os.RemoveAll(dir)
	pkg := filepath.Join(dir, "sota.deb")
	if err := src.downloadCorePackage(ctx, pkg, c); err != nil {
		return Prepared{}, err
	}
	// Same filesystem as the installed binary, allowing an atomic rename.
	if err := os.MkdirAll(dest, 0700); err != nil {
		return Prepared{}, err
	}
	stage, err := os.CreateTemp(dest, "kittend-")
	if err != nil {
		return Prepared{}, err
	}
	name := stage.Name()
	defer func() {
		if result.Path == "" {
			_ = os.Remove(name)
		}
	}()
	err = src.extractPackage(pkg, stage, c)
	if err == nil {
		err = os.Remove(pkg)
	}
	if err == nil {
		err = stage.Chmod(0755)
	}
	if err == nil {
		err = stage.Sync()
	}
	if err = errors.Join(err, stage.Close()); err != nil {
		return Prepared{}, err
	}
	digest, md, err := fileDigests(name)
	if err != nil {
		return Prepared{}, err
	}
	if md != c.CoreMD5 || c.CoreHash != "" && c.CoreHash != digest {
		return Prepared{}, errors.New("Контрольная сумма ядра не совпадает")
	}
	c.CoreHash = digest
	if err := src.probeCore(ctx, name, dir, &c); err != nil {
		return Prepared{}, err
	}
	return Prepared{Release: c, Previous: old, Path: name, Remember: true}, nil
}

func (src source) extractPackage(pkg string, out io.Writer, c Release) error {
	f, err := os.Open(pkg)
	if err != nil {
		return err
	}
	defer f.Close()
	actual, err := src.readSiteMetadata(io.LimitReader(f, metadataLimit))
	if err != nil || actual.Version != c.Version || actual.CoreMD5 != c.CoreMD5 {
		return errSiteMetadata
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return extractCore(f, out, c.CoreHash)
}
