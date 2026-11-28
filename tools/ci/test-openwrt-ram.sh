#!/bin/bash
# Runs in a private mount, network and PID namespace on the package-test root.
set -euo pipefail
root=$1
[[ $$ == 1 ]]
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$root/etc/sota" "$root/tmp/run/sota" "$work/www"
cp -a "$root/etc/config" "$work/config"
mount --bind "$work/config" "$root/etc/config"
mount -t tmpfs tmpfs "$root/etc/sota"
mount -t tmpfs tmpfs "$root/tmp/run/sota"
ip link set lo up
ip addr add 192.0.2.53/32 dev lo
base=http://192.0.2.53:8088
cat > "$root/etc/sota/route-list.txt" <<EOF
{"defaults_installed":true,"manual":"manual.example","lists":[{"url":"$base/routes","text":"198.51.100.1"}],"exceptions":{"files":[{"name":"local.txt","text":"local.example"}],"lists":[{"url":"$base/bypass","text":"198.51.100.2"}]}}
EOF
disk="$root/etc/sota"
old=$(sha256sum "$disk/route-list.txt" | cut -d' ' -f1)
mv "$disk/route-list.txt" "$disk/route-list.txt.$old"
chroot "$root" /bin/sh -ec "uci set sota.main.enabled=0; uci set sota.main.rule_format=2; uci set sota.main.rule_hash=$old; uci commit sota"
ctl=(chroot "$root" /usr/libexec/sota/controller)
"${ctl[@]}" -install-route-defaults
[[ $(chroot "$root" /sbin/uci get sota.main.rule_format) == 3 ]]
hash=$(chroot "$root" /sbin/uci get sota.main.rule_hash)
doc="$disk/route-list.txt.$hash"
ram="$root/tmp/run/sota"
grep -q 'manual.example' "$doc"
grep -q 'local.example' "$doc"
grep -q "$base/routes" "$doc"
[[ ! -e "$disk/route-list.txt.$old" ]]
if grep -q '198.51.100.' "$doc"; then exit 1; fi
"${ctl[@]}" -compile-routes
grep -q '198.51.100.1' "$ram/list.nft"
grep -q '198.51.100.2' "$ram/list.nft"
printf '{"device":"%064d","want_tunnel":false}\n' 0 > "$disk/settings.json"
mount -o remount,ro "$disk"
mount -o remount,bind,ro "$root/etc/config"

# Simulate loss of tmpfs on cold boot while both flash directories are read-only.
rm "$ram/route-cache.$hash"
"${ctl[@]}" -compile-routes
if grep -q "198.51.100." "$ram/list.nft"; then exit 1; fi
grep -q "149.154.160.0/20" "$ram/list.nft"
grep -Fq 'chatgpt.com/' "$ram/list.dns"
grep -q 'manual.example' "$ram/list.dns"
grep -q 'local.example' "$ram/bypass.dns"
echo 198.51.100.11 > "$work/www/routes"
echo 198.51.100.22 > "$work/www/bypass"
python3 -m http.server 8088 --bind 192.0.2.53 --directory "$work/www" >"$work/http.log" 2>&1 &
for _ in {1..50}; do curl --noproxy '*' -fsS "$base/routes" >/dev/null 2>&1 && break; sleep .1; done
"${ctl[@]}" -router -state /etc/sota >"$work/controller.log" 2>&1 &
for _ in {1..100}; do [[ -s "$ram/route-cache.$hash" ]] && break; sleep .1; done
"${ctl[@]}" -compile-routes
grep -q 'listed { .*198.51.100.11' "$ram/list.nft"
grep -q 'bypass { 198.51.100.22 }' "$ram/list.nft"
echo '203.0.113.42/32' > "$work/www/routes"
rm "$work/www/bypass"
"${ctl[@]}" -call network.refresh </dev/null | grep -q '"running":true'
for _ in {1..200}; do
    report=$("${ctl[@]}" -call network.refreshStatus </dev/null)
    [[ $report == *'"running":false'* ]] && break
    sleep .1
done
python3 -c 'import json,sys; r=json.loads(sys.argv[1])["data"]; assert not r["running"] and r["checked"]==5 and r["failed"]==4 and not r.get("error"), r' "$report"
"${ctl[@]}" -compile-routes
grep -q 'listed { .*203.0.113.42' "$ram/list.nft"
grep -q 'bypass { 198.51.100.22 }' "$ram/list.nft"
echo 'PASS preset migration, cold boot, manual refresh, failed-source retention and read-only configuration'
