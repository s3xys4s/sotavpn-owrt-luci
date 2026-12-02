#!/bin/bash
# Install with the real ARM64 Entware opkg into a disposable filesystem.
set -euo pipefail
if [[ $1 != --mounts ]]; then
    [[ $(id -u) == 0 && $(uname -m) == aarch64 ]]
    work=$(mktemp -d)
    trap 'rm -rf "$work"' EXIT
    root="$work/root"
    mkdir -p "$root"/{opt,proc,sys,tmp,etc/ssl/certs,var,dev/net,run,usr,lib,bin,sbin}
    url=https://bin.entware.net/aarch64-k3.10/installer/aarch64-installer.tar.gz
    curl -fsSL --retry 3 "$url" -o "$work/installer"
    echo "a34c04cca5b5da3d8b7f8fa6e2a20f9e9f78b68157129da8754e117b08bcc287  $work/installer" | sha256sum -c -
    tar -xzf "$work/installer" -C "$root/opt"
    mkdir -p "$root/opt"/{lib/opkg,tmp,var/lock}
    sed -i 's|http://bin.entware.net|https://bin.entware.net|g' "$root/opt/etc/opkg.conf"
    cp -L /etc/{resolv.conf,passwd,group,services,protocols} "$root/etc/"
    mkdir -p "$root/etc/alternatives"
    for tool in iptables ip6tables; do
        for suffix in '' -restore -save; do ln -s "/usr/sbin/$tool-legacy$suffix" "$root/etc/alternatives/$tool$suffix"; done
    done
    cp /etc/ssl/certs/ca-certificates.crt "$root/etc/ssl/certs/"
    (cd "$1" && sha256sum -c SHA256SUMS)
    cp "$1"/*.ipk "$root/tmp-package.ipk"
    exec_args=(--mount --propagation private --pid --fork --kill-child --mount-proc)
    unshare "${exec_args[@]}" bash "$0" --mounts "$root"
    exit
fi
root=$2
[[ $$ == 1 ]]
# Read-only host tools stand in for the firmware's shell, iproute2 and xtables.
for d in usr bin sbin lib; do
    mount --bind "/$d" "$root/$d"
    mount -o remount,bind,ro "$root/$d"
done
mount -t proc proc "$root/proc"
mount -t tmpfs -o mode=1777 tmpfs "$root/tmp"
for spec in 'null 1 3' 'zero 1 5' 'random 1 8' 'urandom 1 9' 'net/tun 10 200'; do
    read -r name major minor <<< "$spec"; mknod -m 666 "$root/dev/$name" c "$major" "$minor"
done
ln -s /proc/self/fd "$root/dev/fd"
ln -s /tmp "$root/dev/shm"
rootcmd=(chroot "$root" /usr/bin/env PATH=/usr/bin:/opt/bin:/opt/sbin:/usr/sbin:/sbin:/bin SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt)
# opkg keeps packages that installed successfully when a later download fails.
install_from_feed() {
    local delay status log="$root/tmp/opkg-feed.log"
    for delay in 0 5 15 30; do
        sleep "$delay"
        if "${rootcmd[@]}" opkg "$@" >"$log" 2>&1; then
            cat "$log"
            return 0
        else
            status=$?
        fi
        cat "$log" >&2
        grep -q 'opkg_download: Failed to download' "$log" || return "$status"
    done
    return "$status"
}
install_from_feed update
install_from_feed install busybox ca-bundle libopenssl ip-full ipset flock daemontools-encore sing-box-go
# The package's postinst and all service operations run inside the test network.
unshare --net --mount --propagation private --pid --fork --kill-child --mount-proc \
    python3 tools/ci/entware-regression.py "$root"
