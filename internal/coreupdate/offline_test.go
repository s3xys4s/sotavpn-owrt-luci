package coreupdate

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

func TestManualPackageRejectsUntrustedContent(t *testing.T) {
	const target = "./usr/libexec/sota-connect/kittend"
	fixture := fixtureDeb(t, target, tar.TypeReg, []byte("not an executable"))
	start := bytes.Index(fixture, []byte("data.tar.gz"))
	if start < 0 {
		t.Fatal("missing fixture data")
	}
	makePackage := func(arch, version string) []byte { return append(siteHeader(t, arch, version), fixture[start:]...) }
	pkg := makePackage("arm64", "1.10.0+2300")
	for _, tc := range []struct {
		name      string
		pkg       []byte
		pin, want string
	}{
		{"wrong architecture", makePackage("amd64", "1.10.0+2300"), "", errSiteMetadata.Error()},
		{"old version", makePackage("arm64", "1.0.0+1"), "", errSiteMetadata.Error()},
		{"truncated", pkg[:8], "", errSiteMetadata.Error()},
		{"unknown SHA", pkg, "", "SHA-256"},
		{"tampered tail", append(bytes.Clone(pkg), 0), digestFixture(pkg), "SHA-256"},
		{"invalid inner checksum", pkg, digestFixture(pkg), errSiteMetadata.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p, err := Import(context.Background(), "arm64", dir, bytes.NewReader(tc.pkg), tc.pin)
			if err == nil || !strings.Contains(err.Error(), tc.want) || p.Path != "" {
				t.Fatalf("unexpected result: %v %v", p, err)
			}
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 0 {
				t.Fatal("candidate left behind", err, files)
			}
		})
	}
}
