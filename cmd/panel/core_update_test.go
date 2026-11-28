package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func digestFixture(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func fixtureDeb(t *testing.T, name string, kind byte, payload []byte) []byte {
	t.Helper()
	var member bytes.Buffer
	gz := gzip.NewWriter(&member)
	tarw := tar.NewWriter(gz)
	size := int64(len(payload))
	if kind != tar.TypeReg {
		size = 0
	}
	if err := tarw.WriteHeader(&tar.Header{Name: name, Typeflag: kind, Size: size, Mode: 0755}); err != nil {
		t.Fatal(err)
	}
	if size != 0 {
		if _, err := tarw.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	var deb bytes.Buffer
	deb.WriteString("!<arch>\n")
	for _, m := range []struct {
		name string
		b    []byte
	}{{"debian-binary", []byte("2.0\n")}, {"control.tar.gz", []byte("ignored")}, {"data.tar.gz", member.Bytes()}} {
		fmt.Fprintf(&deb, "%-16s%-12d%-6d%-6d%-8o%-10d%s\n", m.name, 0, 0, 0, 0644, len(m.b), string(byte(96)))
		deb.Write(m.b)
		if len(m.b)%2 != 0 {
			deb.WriteByte('\n')
		}
	}
	return deb.Bytes()
}

func TestReviewedCoreArchive(t *testing.T) {
	payload := []byte("fixture binary")
	hash := digestFixture(payload)
	const path = "./usr/libexec/sota-connect/kittend"
	for _, tc := range []struct {
		name, path string
		kind       byte
		hash       string
		ok         bool
	}{
		{"approved", path, tar.TypeReg, hash, true}, {"wrong digest", path, tar.TypeReg, digestFixture(nil), false},
		{"link", path, tar.TypeSymlink, hash, false}, {"different path", "etc/kittend", tar.TypeReg, hash, false},
		{"traversal", "../usr/libexec/sota-connect/kittend", tar.TypeReg, hash, false}} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := extractCore(bytes.NewReader(fixtureDeb(t, tc.path, tc.kind, payload)), &out, tc.hash)
			if (err == nil) != tc.ok || tc.ok && !bytes.Equal(out.Bytes(), payload) {
				t.Fatalf("output=%q err=%v", out.Bytes(), err)
			}
		})
	}
	if _, err := parseCoreRelease(bundledRelease); err != nil {
		t.Fatal(err)
	}
	if _, err := parseCoreRelease([]byte("{}")); err == nil {
		t.Fatal("accepted empty release")
	}
}

type fixtureUpdateTransport func(*http.Request) (*http.Response, error)

func (f fixtureUpdateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCorePackageDigestAndIdempotentRequest(t *testing.T) {
	saved := updateClient
	t.Cleanup(func() { updateClient = saved })
	const content = "package fixture"
	updateClient = &http.Client{Transport: fixtureUpdateTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != coreCDN || len(r.Header) != 1 || r.Header.Get("Range") == "" {
			t.Fatal("unexpected source or credential header")
		}
		return &http.Response{StatusCode: 200, ContentLength: int64(len(content)), Body: io.NopCloser(strings.NewReader(content)), Header: http.Header{}}, nil
	})}
	for _, tc := range []struct {
		digest string
		ok     bool
	}{{digestFixture([]byte(content)), true}, {digestFixture(nil), false}} {
		path := filepath.Join(t.TempDir(), "candidate.deb")
		err := downloadCorePackage(context.Background(), path, coreRelease{PackageHash: tc.digest})
		if (err == nil) != tc.ok {
			t.Fatalf("digest verification: %v", err)
		}
	}
	a := app{router: &routerControl{update: coreUpdateReport{Running: true}}}
	result, err := a.startCoreUpdate()
	if err != nil || !result.(coreUpdateReport).Running {
		t.Fatal("failed to coalesce running update")
	}
}

func TestResumeCDNTransfer(t *testing.T) {
	saved := updateClient
	t.Cleanup(func() { updateClient = saved })
	for _, changed := range []bool{false, true} {
		calls := 0
		updateClient = &http.Client{Transport: fixtureUpdateTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			hdr := make(http.Header)
			hdr.Set("ETag", `"v1"`)
			length, body := int64(6), "abc"
			if calls == 1 {
				hdr.Set("Content-Range", "bytes 0-5/6")
			} else {
				if r.Header.Get("Range") != "bytes=3-5" || r.Header.Get("If-Range") != `"v1"` {
					t.Fatal("incorrect resume headers", r.Header)
				}
				hdr.Set("Content-Range", "bytes 3-5/6")
				if changed {
					hdr.Set("ETag", `"v2"`)
				}
				length, body = 3, "def"
			}
			return &http.Response{StatusCode: 206, ContentLength: length, Header: hdr, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		var transfer coreTransfer
		var out bytes.Buffer
		retry, err := transfer.readChunk(context.Background(), &out)
		if !retry || err == nil || transfer.offset != 3 {
			t.Fatal("failed to detect interrupted transfer", err)
		}
		_, err = transfer.readChunk(context.Background(), &out)
		if changed {
			if err == nil || out.String() != "abc" {
				t.Fatal("mixed CDN versions")
			}
		} else if err != nil || out.String() != "abcdef" || transfer.offset != 6 {
			t.Fatal("resume failed", err)
		}
	}
}
