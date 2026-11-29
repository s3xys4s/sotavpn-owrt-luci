package coreupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// The vendor publishes the Debian control archive at the beginning of the
// download. A range request reads it without storing the package on the router.
const metadataLimit = 256 << 10

var buildVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+\+([1-9][0-9]{0,8})$`)
var errSiteMetadata = errors.New("Некорректные метаданные пакета Sota")

func (src source) siteRelease(ctx context.Context) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.url, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", metadataLimit-1))
	resp, err := requestClient(ctx).Do(req)
	if err != nil {
		return Release{}, errors.New("Не удалось скачать пакет с сайта Sota")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return Release{}, fmt.Errorf("Sota CDN HTTP %d", resp.StatusCode)
	}
	return src.readSiteMetadata(io.LimitReader(resp.Body, metadataLimit))
}

func (src source) readSiteMetadata(input io.Reader) (Release, error) {
	var result Release
	var prefix [8]byte
	if _, e := io.ReadFull(input, prefix[:]); e != nil || string(prefix[:]) != "!<arch>\n" {
		return result, errSiteMetadata
	}
	for {
		name, size, err := readDebHeader(input)
		if err != nil || size > metadataLimit {
			return result, errSiteMetadata
		}
		if name == "control.tar.gz" {
			b, e := io.ReadAll(io.LimitReader(input, size))
			if e != nil || int64(len(b)) != size {
				return result, errSiteMetadata
			}
			return src.controlMetadata(b)
		}
		if name != "debian-binary" || size != 4 {
			return result, errSiteMetadata
		}
		var version [4]byte
		if _, e := io.ReadFull(input, version[:]); e != nil || string(version[:]) != "2.0\n" {
			return result, errSiteMetadata
		}
	}
}

func readDebHeader(r io.Reader) (string, int64, error) {
	var header [60]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || string(header[58:]) != string([]byte{96, 10}) {
		return "", 0, errSiteMetadata
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(header[48:58])), 10, 64)
	if err != nil || size < 0 || size > maxDeb {
		return "", 0, errSiteMetadata
	}
	return strings.TrimRight(string(header[:16]), " /"), size, nil
}

func (src source) controlMetadata(data []byte) (Release, error) {
	var c Release
	gz, e := gzip.NewReader(bytes.NewReader(data))
	if e != nil {
		return c, errSiteMetadata
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 2<<20))
	var pkg, arch string
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return c, errSiteMetadata
		}
		name := strings.TrimPrefix(h.Name, "./")
		if name != "control" && name != "md5sums" {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Size > 512<<10 {
			return c, errSiteMetadata
		}
		b, e := io.ReadAll(tr)
		if e != nil {
			return c, errSiteMetadata
		}
		for _, line := range strings.Split(string(b), "\n") {
			if name == "control" {
				key, value, _ := strings.Cut(line, ": ")
				switch key {
				case "Architecture":
					arch = value
				case "Package":
					pkg = value
				case "Version":
					c.Version = value
				}
			} else {
				f := strings.Fields(line)
				if len(f) == 2 && strings.TrimPrefix(f[1], "./") == "usr/libexec/sota-connect/kittend" {
					c.CoreMD5 = f[0]
				}
			}
		}
	}
	match := buildVersion.FindStringSubmatch(c.Version)
	digest, e := hex.DecodeString(c.CoreMD5)
	if pkg != "sotavpn" || arch != src.arch || match == nil || e != nil || len(digest) != md5.Size {
		return c, errSiteMetadata
	}
	c.Build, _ = strconv.Atoi(match[1])
	return c, nil
}

func fileDigests(path string) (string, string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", "", e
	}
	defer f.Close()
	sha, md := sha256.New(), md5.New()
	_, e = io.Copy(io.MultiWriter(sha, md), f)
	return hex.EncodeToString(sha.Sum(nil)), hex.EncodeToString(md.Sum(nil)), e
}

func (src source) verifyCoreELF(path string) error {
	f, e := elf.Open(path)
	if e != nil {
		return errSiteMetadata
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS64 || f.Machine != src.machine || (f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN) {
		return errSiteMetadata
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return errSiteMetadata
		}
	}
	return nil
}
