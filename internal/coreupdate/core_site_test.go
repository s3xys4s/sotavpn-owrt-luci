package coreupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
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
	release, err := arm64.siteRelease(context.Background())
	if err != nil || release.Version != "1.10.0+2300" || release.Build != 2300 {
		t.Fatal(release, err)
	}
	for _, bad := range [][]byte{data[:100], siteHeader(t, "amd64", "1.10.0+2300"), siteHeader(t, "arm64", "beta")} {
		if _, err := arm64.readSiteMetadata(bytes.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid package metadata")
		}
	}
}
