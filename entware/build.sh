#!/bin/sh
# Build the Entware gzip/tar IPK format. Run from the repository root.
set -eu
dest=${1:-build/entware}
engine=${2:-build/arm64/kittend}
mkdir -p "$dest"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pkg=sota-entware
ver=0.4.0-1
arch=aarch64-3.10
printf '%s  %s\n' bde34f88ab454f2f8d7ee2c24dba2eff94da4371969d05f5c0b45faf3f824af8 "$engine" | sha256sum -c -
mkdir -p "$work/data" "$work/control"
cp -R entware/files/. "$work/data/"
lib="$work/data/opt/libexec/sota"
install -m755 "$engine" "$lib/kittend"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags entware -trimpath -ldflags='-s -w' -o "$lib/controller" ./cmd/panel
# The upstream smartdns package also enables an independent port-53 service.
# Install its verified binary privately so the router retains its DNS service.
curl -fLsS --retry 3 https://bin.entware.net/aarch64-k3.10/smartdns_46.1-1_aarch64-3.10.ipk -o "$work/dns.ipk"
echo "220b73eff5be179789c2ae0ccf2b5185150ebbfdeb7ce4dc9ed50a8ffff7180c  $work/dns.ipk" | sha256sum -c -
tar -xzOf "$work/dns.ipk" ./data.tar.gz >"$work/dns.tar.gz"
tar -xzOf "$work/dns.tar.gz" ./opt/sbin/smartdns >"$lib/smartdns"
doc="$work/data/opt/share/doc/sota-entware"
mkdir -p "$doc"
source_url=https://codeload.github.com/pymumu/smartdns/tar.gz/refs/tags/Release46.1
curl -fLsS --retry 3 "$source_url" -o "$work/smartdns-source.tar.gz"
echo "6307503fa409b9c6b87556d1b1f8eaf99c7be5b06a9d479ec3589c875391a6b3  $work/smartdns-source.tar.gz" | sha256sum -c -
tar -xzOf "$work/smartdns-source.tar.gz" smartdns-Release46.1/LICENSE >"$doc/SmartDNS-LICENSE"
printf 'SmartDNS 46.1 (GPL-3.0-or-later)\nSource: %s\nEntware recipe: %s\n' "$source_url" \
    https://github.com/Entware/entware-packages/tree/master/net/smartdns >"$doc/SmartDNS-source"
chmod 755 "$lib/"* "$work/data/opt/etc/init.d/S90sota" "$work/data/opt/etc/ndm/netfilter.d/90-sota.sh"
chmod 700 "$work/data/opt/etc/sota"; chmod 600 "$work/data/opt/etc/sota/network.conf"
cp entware/control/* "$work/control/"
chmod 755 "$work/control/postinst" "$work/control/prerm"
cat >"$work/control/control" <<EOF
Package: $pkg
Version: $ver
Architecture: $arch
Maintainer: Sota Gateway contributors
Section: net
Depends: libc, libpthread, libopenssl, libssp, librt, ca-bundle, ip-full, ipset, flock, daemontools-encore
Description: Sota Gateway web panel, VPN service and selective routing for ARM64 Entware on Keenetic and Netcraze (experimental)
EOF
echo /opt/etc/sota/network.conf >"$work/control/conffiles"
archive() { tar --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 -C "$1" -czf "$2" .; }
archive "$work/data" "$work/data.tar.gz"
archive "$work/control" "$work/control.tar.gz"
printf '2.0\n' >"$work/debian-binary"
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 -czf "$dest/${pkg}_${ver}_${arch}.ipk" -C "$work" ./debian-binary ./control.tar.gz ./data.tar.gz
(cd "$dest" && sha256sum "${pkg}_${ver}_${arch}.ipk" >SHA256SUMS)
