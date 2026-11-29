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
	result, err := Fetch(context.Background(), runtime.GOARCH, dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || filepath.Join(dir, files[0].Name()) != result.Path || result.Release.Runtime == "" {
		t.Fatal("only the verified executable should survive", files, err)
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
	if _, err := Fetch(context.Background(), "arm64", dir); err == nil {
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
