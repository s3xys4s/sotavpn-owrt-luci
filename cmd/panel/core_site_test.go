package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func siteHeader(t *testing.T, arch, version string) []byte {
	t.Helper()
	var z bytes.Buffer
	g := gzip.NewWriter(&z)
	a := tar.NewWriter(g)
	for _, f := range []struct{ p, b string }{{"./control", "Package: sotavpn\nVersion: " + version + "\nArchitecture: " + arch + "\n"}, {"./md5sums", strings.Repeat("a", 32) + "  usr/libexec/sota-connect/kittend\n"}} {
		if err := a.WriteHeader(&tar.Header{Name: f.p, Typeflag: tar.TypeReg, Size: int64(len(f.b)), Mode: 0644}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(a, f.b); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.WriteString("!<arch>\n")
	for _, f := range []struct {
		name string
		b    []byte
	}{{"debian-binary", []byte("2.0\n")}, {"control.tar.gz", z.Bytes()}} {
		fmt.Fprintf(&out, "%-16s%-12d%-6d%-6d%-8o%-10d%c\n", f.name, 0, 0, 0, 0644, len(f.b), 96)
		out.Write(f.b)
		if len(f.b)%2 == 1 {
			out.WriteByte('\n')
		}
	}
	return out.Bytes()
}

func TestWebsiteReleaseDiscovery(t *testing.T) {
	saved := updateClient
	t.Cleanup(func() { updateClient = saved })
	// A future build can be discovered without a GitHub tag or gateway release.
	data := siteHeader(t, "arm64", "1.10.0+2300")
	updateClient = &http.Client{Transport: fixtureUpdateTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != coreCDN || r.Header.Get("Range") != "bytes=0-262143" || len(r.Header) != 1 {
			t.Fatal("invalid CDN metadata request")
		}
		return &http.Response{StatusCode: 206, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	release, err := siteRelease(context.Background())
	if err != nil || release.Version != "1.10.0+2300" || release.Build != 2300 {
		t.Fatal(release, err)
	}
	for _, bad := range [][]byte{data[:100], siteHeader(t, "amd64", "1.10.0+2300"), siteHeader(t, "arm64", "beta")} {
		if _, err := readSiteMetadata(bytes.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid package metadata")
		}
	}
}

func TestAutomaticCoreSchedule(t *testing.T) {
	saved := updateClient
	t.Cleanup(func() { updateClient = saved })
	var requests atomic.Int32
	updateClient = &http.Client{Transport: fixtureUpdateTransport(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	})}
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
