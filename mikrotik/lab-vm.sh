#!/bin/sh
# Run on a dedicated Linux development host with KVM and iproute2.
set -eu
lab=${LAB_DIR:-/var/lib/sota-chr-sdk}
version=7.24.6
arch=${ARCH:-$(uname -m)}
case "$arch" in
    arm64|aarch64) arch=arm64; qemu=qemu-system-aarch64; suffix=-arm64; digest=eeec0ee0105c7f295046b584464663707008bf19b3293b9a56be2d502665bae4 ;;
    amd64|x86_64) arch=amd64; qemu=qemu-system-x86_64; suffix=''; digest=692672e6cac9cfaa4f37c6334d07760d49e074b50befc61f0904270553f17126 ;;
    *) echo 'CHR lab supports arm64 or amd64' >&2; exit 2 ;;
esac
run=$lab/vm
user=sota-chr-qemu
ns=sota-chr-client
bridge=schr-br
tap=schr-tap
mkdir -p "$lab/downloads"
owner="$lab/network.owner"
running() {
    [ -S "$run/monitor" ] && python3 - "$run/monitor" <<'PY'
import socket,sys
s=socket.socket(socket.AF_UNIX); s.settimeout(1)
try: s.connect(sys.argv[1])
except OSError: sys.exit(1)
PY
}
halt() {
    if running; then
        python3 - "$run/monitor" <<'PY'
import socket,sys
with socket.socket(socket.AF_UNIX) as sock:
    sock.connect(sys.argv[1]); sock.settimeout(5)
    greeting = b""
    while b"(qemu)" not in greeting:
        data = sock.recv(4096)
        if not data: sys.exit("QEMU monitor closed")
        greeting += data
    sock.sendall(b"quit\r\n")
    try:
        while sock.recv(4096): pass
    except (ConnectionResetError, TimeoutError): pass
PY
        for i in $(seq 1 50); do running || return 0; sleep .2; done
        echo 'CHR did not shut down' >&2; return 1
    fi
}
case "${1:-up}" in
    power-off) halt; exit ;;
    down) [ -f "$owner" ] || exit 0
        halt
        ip netns del "$ns" 2>/dev/null || :
        ip link del "$tap" 2>/dev/null || :
        ip link del "$bridge" 2>/dev/null || :
        rm -f "$owner"
        exit ;;
    up) ;;
    *) exit 2 ;;
esac
running && exit 0
id "$user" >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin -G kvm "$user"
install -d -m 0700 -o "$user" -g "$(id -gn "$user")" "$run"
name="chr-$version$suffix.img"
if [ ! -f "$run/router.raw" ]; then
    archive="$lab/downloads/$name.zip"
    if [ ! -f "$archive" ]; then
        curl -fLsS --retry 2 "https://download.mikrotik.com/routeros/$version/$name.zip" -o "$archive.part"
        mv "$archive.part" "$archive"
    fi
    echo "$digest  $archive" | sha256sum -c -
    unzip -p "$archive" "$name" > "$run/router.part"
    truncate -s 1G "$run/router.part"
    chown "$user" "$run/router.part"
    mv "$run/router.part" "$run/router.raw"
fi
if [ ! -f "$owner" ]; then
    for dev in "$bridge" "$tap" schr-peer; do
        if ip link show "$dev" >/dev/null 2>&1; then echo "Existing interface: $dev" >&2; exit 1; fi
    done
    if ip netns list | grep -q "^$ns\b"; then echo "Existing namespace: $ns" >&2; exit 1; fi
    (umask 077; set -C; echo sota-chr-sdk > "$owner")
fi
ip link show "$bridge" >/dev/null 2>&1 || ip link add "$bridge" type bridge
ip link set "$bridge" up
if ! ip link show "$tap" >/dev/null 2>&1; then ip tuntap add "$tap" mode tap user "$user"; fi
ip link set "$tap" master "$bridge"; ip link set "$tap" up
ip netns list | grep -q "^$ns\b" || ip netns add "$ns"
if ! ip link show schr-peer >/dev/null 2>&1; then
    ip link add schr-peer type veth peer name lan0 netns "$ns"
fi
ip link set schr-peer master "$bridge"; ip link set schr-peer up
ip -n "$ns" link set lo up; ip -n "$ns" link set lan0 up
ip -n "$ns" addr replace 192.0.2.10/24 dev lan0
ip -n "$ns" route replace default via 192.0.2.1 dev lan0
if [ "$arch" = arm64 ]; then
    firmware=${CHR_EFI:-/usr/share/qemu-efi-aarch64/QEMU_EFI.fd}
    [ -r "$firmware" ] || { echo 'Install qemu-efi-aarch64 or set CHR_EFI' >&2; exit 1; }
    if [ "${CHR_ACCEL:-kvm}" = tcg ]; then
        set -- -machine virt,accel=tcg,gic-version=2 -cpu cortex-a72 -bios "$firmware"
    else
        set -- -machine virt,accel=kvm,gic-version=host -cpu host -bios "$firmware"
    fi
else
    set -- -machine q35,accel=kvm -cpu host
fi
umask 077
cpu=${CHR_CPU:-$(python3 -c 'import os; print(min(os.sched_getaffinity(0)))')}
taskset -c "$cpu" setpriv --reuid="$user" --regid="$(id -gn "$user")" --init-groups "$qemu" "$@" -smp 1 -m 768 \
    -daemonize -display none -pidfile "$run/qemu.pid" \
    -serial "unix:$run/serial,server=on,wait=off" -monitor "unix:$run/monitor,server=on,wait=off" \
    -drive "file=$run/router.raw,if=virtio,format=raw" \
    -netdev user,id=wan,hostfwd=tcp:127.0.0.1:22361-:22 -device virtio-net-pci,romfile=,netdev=wan,mac=52:54:00:4d:4b:01 \
    -netdev "tap,id=lan,ifname=$tap,script=no,downscript=no" -device virtio-net-pci,romfile=,netdev=lan,mac=52:54:00:4d:4b:02
