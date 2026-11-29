package coreupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// These digests identify the official ARM64 1.9.2+2228 distribution.
var arm2228 = Release{Version: "1.9.2+2228", Build: 2228, Runtime: "kittencore/0.10.12 sing-box/v1.14.4-catconnect.10", PackageHash: "a14feaee3703b9cf24751265f52dd1196330381c58232ad1ec4d833af9a36440", CoreHash: "0e28a9d2358261011adedbb297cf55e809b1b83945c09cea3330203699e704da"}

func nativeSource(arch string) (source, error) {
	switch arch {
	case "arm64":
		return arm64, nil
	case "amd64":
		return source{x64CDN, "amd64", elf.EM_X86_64, x64Release}, nil
	}
	return source{}, errors.New("unsupported engine architecture")
}

func knownRelease(src source, digest string) (Release, bool) {
	base, err := parseCoreRelease(src.catalog)
	if err == nil && (base.CoreHash == digest || base.PackageHash == digest) {
		return base, true
	}
	if src.arch == "arm64" && (arm2228.CoreHash == digest || arm2228.PackageHash == digest) {
		return arm2228, true
	}
	return Release{}, false
}

// Import reads an uploaded package once. No executable is started until the
// digest of the entire stream matches a trusted digest independent of the upload.
func Import(ctx context.Context, arch, dir string, input io.Reader, trustedPackage string) (out Prepared, err error) {
	src, err := nativeSource(arch)
	if err != nil {
		return out, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return out, err
	}
	lim := &io.LimitedReader{R: input, N: maxDeb + 1}
	hash := sha256.New()
	data := io.TeeReader(lim, hash)
	var header bytes.Buffer
	release, err := src.readSiteMetadata(io.TeeReader(io.LimitReader(data, metadataLimit), &header))
	if err != nil {
		return out, err
	}
	base, err := parseCoreRelease(src.catalog)
	if err != nil || release.Build < base.Build || release.Build == base.Build && release.Version != base.Version {
		return out, errSiteMetadata
	}
	f, err := os.CreateTemp(dir, "kittend-")
	if err != nil {
		return out, err
	}
	defer func() {
		f.Close()
		if out.Path == "" {
			os.Remove(f.Name())
		}
	}()
	err = extractCore(io.MultiReader(&header, data), f, "")
	if err != nil {
		return out, err
	}
	if _, err = io.Copy(io.Discard, data); err != nil {
		return out, err
	}
	if lim.N == 0 {
		return out, errors.New("пакет превышает 128 МиБ")
	}
	release.PackageHash = hex.EncodeToString(hash.Sum(nil))
	known, ok := knownRelease(src, release.PackageHash)
	if !ok && release.PackageHash != strings.TrimSpace(trustedPackage) {
		return out, errors.New("Неизвестный SHA-256 пакета. Укажите доверенную сумму в настройках администратора")
	}
	if err = f.Chmod(0700); err != nil {
		return out, err
	}
	if err = f.Close(); err != nil {
		return out, err
	}
	digest, md, err := fileDigests(f.Name())
	if err != nil {
		return out, err
	}
	if md != release.CoreMD5 || ok && (known.Version != release.Version || known.CoreHash != digest) {
		return out, errSiteMetadata
	}
	if release.Build == base.Build && digest != base.CoreHash {
		return out, errSiteMetadata
	}
	release.CoreHash = digest
	if ok {
		release.Runtime = known.Runtime
	}
	return src.probeOffline(ctx, dir, f.Name(), release)
}

func (src source) probeOffline(ctx context.Context, dir, path string, r Release) (Prepared, error) {
	work, err := os.MkdirTemp(dir, "verify-")
	if err != nil {
		return Prepared{}, err
	}
	defer os.RemoveAll(work)
	if err = src.probeCore(ctx, path, work, &r); err != nil {
		return Prepared{}, err
	}
	return Prepared{Path: path, Release: r, Remember: true}, nil
}

// LoadFallback reads only the operator's mounted file; the executable copy is in tmpfs.
func LoadFallback(ctx context.Context, arch, dir, path string, pin Release) (out Prepared, err error) {
	src, err := nativeSource(arch)
	if err != nil {
		return out, err
	}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 96<<20 {
		return out, errSiteMetadata
	}
	dest, err := os.CreateTemp(dir, "kittend-")
	if err != nil {
		return out, err
	}
	defer func() {
		dest.Close()
		if out.Path == "" {
			os.Remove(dest.Name())
		}
	}()
	n, err := io.Copy(dest, io.LimitReader(f, (96<<20)+1))
	if err != nil || n != st.Size() {
		return out, errSiteMetadata
	}
	if err = dest.Chmod(0700); err != nil {
		return out, err
	}
	if err = dest.Close(); err != nil {
		return out, err
	}
	digest, md, err := fileDigests(dest.Name())
	if err != nil {
		return out, err
	}
	r, ok := knownRelease(src, digest)
	if pin.CoreHash != "" {
		if digest != pin.CoreHash || ok && pin.Version != r.Version {
			return out, errSiteMetadata
		}
	}
	if !ok {
		if pin.CoreHash != "" {
			r = pin
		} else {
			// For future builds the administrator supplies an independent trust anchor.
			if digest != os.Getenv("SOTA_TRUSTED_CORE_SHA256") {
				return out, errors.New("untrusted fallback core SHA-256")
			}
			meta, err := os.Open(filepath.Join(filepath.Dir(path), "release.json"))
			if err != nil {
				return out, err
			}
			defer meta.Close()
			if err = json.NewDecoder(io.LimitReader(meta, 4096)).Decode(&r); err != nil || r.CoreHash != digest {
				return out, errSiteMetadata
			}
		}
		parts := buildVersion.FindStringSubmatch(r.Version)
		if parts == nil {
			return out, errSiteMetadata
		}
		r.Build, _ = strconv.Atoi(parts[1])
		r.Runtime = ""
		base, e := parseCoreRelease(src.catalog)
		if e != nil || r.Build <= base.Build {
			return out, errSiteMetadata
		}
	}
	r.CoreMD5 = md
	return src.probeOffline(ctx, dir, dest.Name(), r)
}
