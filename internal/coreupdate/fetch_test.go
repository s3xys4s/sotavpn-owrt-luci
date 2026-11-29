package coreupdate

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// An optional vendor artifact exercises the whole cold-start path on its native CPU.
func TestColdBootPackage(t *testing.T) {
	path := os.Getenv("SOTA_TEST_DEB")
	if path == "" {
		t.Skip("set SOTA_TEST_DEB to the official package for this CPU")
	}
	saved := updateClient
	t.Cleanup(func() { updateClient = saved })
	updateClient = &http.Client{Transport: fixtureUpdateTransport(func(r *http.Request) (*http.Response, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		w := httptest.NewRecorder()
		w.Header().Set("ETag", "\"fixture\"")
		http.ServeContent(w, r, "sota.deb", time.Time{}, f)
		return w.Result(), nil
	})}
	dir := t.TempDir()
	result, err := Fetch(context.Background(), runtime.GOARCH, dir, Release{})
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || filepath.Join(dir, files[0].Name()) != result.Path || result.Release.Runtime == "" {
		t.Fatal("only the verified executable should survive", files, err)
	}
	// Exercise the periodic path against the very same official package.
	checked, err := Fetch(context.Background(), runtime.GOARCH, dir, result.Release)
	if err != nil || checked.Path != "" || checked.Release.CoreHash != result.Release.CoreHash {
		t.Fatal("warm check did not reuse the verified binary", checked, err)
	}
}

func TestRAMRefreshReadsOnlyMetadata(t *testing.T) {
	installed := Release{Build: 2300, Version: "1.10.0+2300", Runtime: "fixture", CoreMD5: strings.Repeat("a", 32), CoreHash: strings.Repeat("b", 64)}
	saved := updateClient
	t.Cleanup(func() { updateClient = saved })
	for _, version := range []string{installed.Version, "1.10.0+2301", "1.10.0+2299"} {
		header := siteHeader(t, "arm64", version)
		calls := 0
		updateClient = &http.Client{Transport: fixtureUpdateTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Header.Get("Range") != "bytes=0-262143" {
				t.Fatal("warm check fetched the full package")
			}
			w := httptest.NewRecorder()
			w.Write(header)
			return w.Result(), nil
		})}
		result, err := Fetch(context.Background(), "arm64", t.TempDir(), installed)
		if calls != 1 || result.Path != "" || (err != nil) != (version == "1.10.0+2299") {
			t.Fatalf("%s: %d requests, result %+v, error %v", version, calls, result, err)
		}
		if err == nil && (result.Release.Version != version || result.Release.CoreHash != installed.CoreHash) {
			t.Fatal("lost verified engine identity", result.Release)
		}
	}
}

func TestColdBootRejectsCorruptPackage(t *testing.T) {
	saved := updateClient
	t.Cleanup(func() { updateClient = saved })
	header := siteHeader(t, "arm64", "2.0.0+9999")
	updateClient = &http.Client{Transport: fixtureUpdateTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		w.Header().Set("ETag", "\"fixture\"")
		http.ServeContent(w, r, "broken.deb", time.Time{}, bytes.NewReader(header))
		return w.Result(), nil
	})}
	dir := t.TempDir()
	if _, err := Fetch(context.Background(), "arm64", dir, Release{}); err == nil {
		t.Fatal("accepted incomplete Debian package")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("temporary files survived rejection", files, err)
	}
}

func TestParallelRangeAssembly(t *testing.T) {
	content := bytes.Repeat([]byte("0123456789ABCDEF!"), downloadChunk/3)
	for _, changed := range []bool{false, true} {
		saved := updateClient
		updateClient = &http.Client{Transport: fixtureUpdateTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			tag := "\"v1\""
			if !strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
				if r.Header.Get("If-Range") != tag {
					t.Error("missing validator")
				}
				if changed {
					tag = "\"v2\""
				}
			}
			w.Header().Set("ETag", tag)
			http.ServeContent(w, r, "data.deb", time.Time{}, bytes.NewReader(content))
			return w.Result(), nil
		})}
		dest := filepath.Join(t.TempDir(), "package.deb")
		err := arm64.downloadCorePackage(context.Background(), dest, Release{PackageHash: digestFixture(content)})
		updateClient = saved
		if changed && err == nil || !changed && err != nil {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
	}
}
