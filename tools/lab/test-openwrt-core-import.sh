#!/bin/bash
# Usage on ARM64: unshare --net --mount --pid --fork --kill-child --mount-proc \
#   bash tools/lab/test-openwrt-core-import.sh DISPOSABLE_OPENWRT_ROOT TRUSTED_ARM64_DEB EXPECTED_CORE_SHA256
set -euo pipefail
[[ $$ == 1 && $# == 3 ]]
root=$(realpath "$1")
package=$(realpath "$2")
expected=$3
[[ -x "$root/usr/libexec/sota/controller" && $expected =~ ^[[:xdigit:]]{64}$ ]]
mount --make-rprivate /
mount -t proc proc "$root/proc"
mount -t tmpfs tmpfs "$root/tmp"
mount -t tmpfs tmpfs "$root/etc/sota"
mount --bind "$root/usr/libexec/sota" "$root/usr/libexec/sota"
mount -o remount,bind,ro "$root/usr/libexec/sota"
ip link set lo up
run=(chroot "$root")
"${run[@]}" /bin/sh -ec 'mkdir -p /tmp/lock /var/run/ubus; /sbin/ubusd >/tmp/ubus.log 2>&1 &'
for _ in {1..40}; do "${run[@]}" ubus list >/dev/null 2>&1 && break; sleep .25; done
"${run[@]}" /sbin/procd -S >"$root/tmp/procd.log" 2>&1 &
"${run[@]}" /sbin/rpcd >"$root/tmp/rpcd.log" 2>&1 &
for _ in {1..40}; do "${run[@]}" ubus list service | grep -qx service && break; sleep .25; done
"${run[@]}" /etc/init.d/sota start
for _ in {1..60}; do
    "${run[@]}" ubus call sota status 2>/dev/null | grep -q '"core_responding": true' && break
    sleep .25
done
"${run[@]}" ubus call sota status | grep -q '"core_responding": true'
python3 - "$root" "$package" <<'PY'
import base64, http.client, json, os, socket, subprocess, sys
root, path = sys.argv[1:]
def ubus(method, params):
    cmd = ["chroot", root, "ubus", "call", "sota", method, json.dumps(params)]
    result=subprocess.run(cmd,capture_output=True)
    if result.returncode:
        raise RuntimeError("ubus "+method+" failed with status "+str(result.returncode))
    return json.loads(result.stdout)["data"]

# Exercise the actual LuCI adapter at both ends, and the standalone RPC format
# between them to keep this test fast on a small board.
class Local(http.client.HTTPConnection):
    def connect(self):
        self.sock=socket.socket(socket.AF_UNIX)
        self.sock.settimeout(65)
        self.sock.connect(root+"/tmp/run/sota/rpc.sock")
offset=0
token=""
size=os.path.getsize(path)
with open(path,"rb") as src:
    while offset<size:
        remaining=size-offset
        length=12*1024
        if offset and remaining>length:
            length=min(128*1024,remaining-length)
        chunk=src.read(length)
        final=offset+len(chunk)==size
        args=dict(transfer=token,offset=offset,chunk=base64.b64encode(chunk).decode(),final=final)
        if offset==0 or final:
            result=ubus("corePart",args)
        else:
            conn=Local("localhost")
            conn.request("POST","/rpc",json.dumps(dict(jsonrpc="2.0",id=1,method="core.part",params=args)),{"Content-Type":"application/json"})
            result=json.load(conn.getresponse())["result"]
            conn.close()
        token=result["transfer"]
        offset+=len(chunk)
assert result["version"]
print("Verified",result["version"],flush=True)
print(ubus("coreApply",{"transfer":token}),flush=True)
PY
[[ $(sha256sum "$root/tmp/run/sota/kittend" | cut -d' ' -f1) == "$expected" ]]
pid=$("${run[@]}" ubus call service list '{"name":"sota"}' | python3 -c 'import json,sys; print(json.load(sys.stdin)["sota"]["instances"]["core"]["pid"])')
[[ /proc/$pid/exe -ef "$root/tmp/run/sota/kittend" ]]
echo 'PASS manual import, actual procd activation, packaged engine on read-only storage'
