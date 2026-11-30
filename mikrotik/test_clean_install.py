"""Exercise configurator downloads on a disposable, initially empty CHR."""
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import secrets
import socket
import struct
import subprocess
import sys
import time
import traceback

from router import LAB, PORT, call, reboot, ssh_command, wait

CLIENT_NS = os.environ.get("SOTA_TEST_CLIENT_NS","sota-clean-client")
LAN = "192.0.2.10"
ROUTER = "192.0.2.1"
OWNER = 'comment="sota-configurator-v1"'
BOX = '[/container/find where name="sota-vpn" and ' + OWNER + ']'
HOSTS = {
    "youtube": ["www.youtube.com", "i.ytimg.com"],
    "discord": ["discord.com", "cdn.discordapp.com"],
    "instagram": ["www.instagram.com", "instagram.com"],
    "meta": ["www.facebook.com", "www.whatsapp.com"],
    "twitter": ["x.com", "abs.twimg.com"],
    "chatgpt": ["chatgpt.com", "auth.openai.com"],
    "telegram": [],
}
CASES = Path("/run") / (LAB.name + "-cases")
PROBE = Path(os.environ.get("SOTA_EGRESS_PROBE", "/var/lib/sota-chr-sdk/src/tools/egress_probe.py"))
EVIDENCE = LAB / "results.jsonl"


def record(event, **data):
    row = json.dumps(dict(event=event, **data), ensure_ascii=False)
    with EVIDENCE.open("a") as out:
        print(row, file=out)
    print(row, flush=True)


def ns(*args, timeout=30):
    p = subprocess.run(["ip", "netns", "exec", CLIENT_NS, *args], capture_output=True, text=True, timeout=timeout)
    if p.returncode:
        raise RuntimeError("LAN probe failed: " + p.stderr.strip()[-160:])
    return p.stdout.strip()


def dns_addresses(host, resolver=ROUTER):
    token = secrets.randbelow(65536)
    question = b"".join(bytes([len(label)]) + label.encode("ascii") for label in host.split(".")) + b"\x00"
    query = struct.pack("!6H", token, 0x100, 1, 0, 0, 0) + question + struct.pack("!HH", 1, 1)
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.connect((resolver,53)); sock.settimeout(6)
        sock.send(query); reply = sock.recv(4096)
    tx, flags, qn, answers, _, _ = struct.unpack_from("!6H",reply)
    if tx != token or not flags & 0x8000 or flags & 15 or qn != 1:
        raise RuntimeError("unsuccessful DNS A response for "+host)
    offset = 12 + len(question) + 4
    addresses = []
    for _ in range(answers):
        while reply[offset] and reply[offset] & 0xc0 != 0xc0:
            offset += 1 + reply[offset]
        offset += 2 if reply[offset] else 1
        typ, cls, _, size = struct.unpack_from("!HHIH", reply, offset)
        offset += 10
        if typ == 1 and cls == 1 and size == 4:
            addresses.append(socket.inet_ntoa(reply[offset:offset+size]))
        offset += size
    if not addresses: raise RuntimeError("no IPv4 records for " + host)
    return addresses


def upload(local, remote):
    opts = ["-q","-o","BatchMode=yes","-o","StrictHostKeyChecking=yes","-o","IdentitiesOnly=yes",
            "-o","UserKnownHostsFile="+str(LAB/"known_hosts"),"-o","ControlPath="+str(LAB/"ssh-control"),
            "-i",str(LAB/"admin_ed25519"),"-P",str(PORT)]
    subprocess.run(["sftp",*opts,"-b","-","admin@127.0.0.1"], input=f'put "{local}" "{remote}"\n',
                   text=True, check=True, stdout=subprocess.DEVNULL)


def run_download(case, action, success=True):
    folder=CASES/case
    meta=json.loads((folder/"case.json").read_text())
    src=folder/("sota-"+action+".rsc")
    assert hashlib.sha256(src.read_bytes()).hexdigest()==meta["checksums"][action]
    dst="check-sota-"+action+".rsc"
    upload(src,dst)
    try:
        if not success:
            assert action=="check"
            result=subprocess.run([*ssh_command(),"/import file-name="+dst],text=True,capture_output=True,timeout=60)
            if "Script Error:" not in result.stdout:
                raise AssertionError("preflight did not reject the conflicting configuration")
            return result.stdout
        out=call("/import file-name="+dst,timeout=1800)
        ok="Script file loaded and executed successfully" in out or (action=="status" and "connected" in out)
        if success != ok:
            raise RuntimeError("unexpected import result for "+action)
        return out
    finally:
        call('/file/remove [find where name="'+dst+'"]')


def full_probe():
    ips=json.loads(ns(sys.executable,str(PROBE)))
    if ips["tcp"] != ips["udp"]: raise RuntimeError("HTTPS/UDP exits differ")
    return ips["tcp"]


def ready():
    return (call(':put [/container/get '+BOX+' running]')=="true"
            and "connected" == call('/container/shell '+BOX+' cmd="/sota status" no-sh'))


def monitor(command):
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(5)
        sock.connect(str(LAB/"vm/monitor"))
        def reply():
            data=b""
            while b"(qemu)" not in data:
                chunk=sock.recv(4096)
                if not chunk: raise RuntimeError("QEMU monitor closed")
                data+=chunk
            return data
        reply()
        sock.sendall(command.encode("ascii")+b"\r\n")
        if b"Error:" in reply(): raise RuntimeError("QEMU capture command failed")


def syn_count(pcap, address):
    query=f"ip and dst host {address} and tcp dst port 443 and tcp[tcpflags] & (tcp-syn|tcp-ack) == tcp-syn"
    result=subprocess.run(["tcpdump","-nn","-r",str(pcap),query],check=True,text=True,capture_output=True)
    return len(result.stdout.splitlines())


def counted_request(host, address, expected):
    # The independent WAN capture also sees FastTracked frames. Scope both taps
    # to this disposable VM; only retain SYN counts after the request.
    from contextlib import ExitStack
    from tempfile import TemporaryDirectory
    ipaddress.IPv4Address(address)
    counter=':put [/interface/get [find where name="sota-veth0"] tx-packet]'
    before=int(call(counter))
    with TemporaryDirectory(dir="/run") as temp:
        capture=Path(temp)
        owner=(LAB/"vm").stat()
        os.chown(temp,owner.st_uid,owner.st_gid)
        with ExitStack() as stack:
            for nic in ("lan","wan"):
                name="sota"+secrets.token_hex(5)
                monitor(f"object_add filter-dump,id={name},netdev={nic},file={capture}/{nic}.pcap,maxlen=54")
                stack.callback(monitor,"object_del "+name)
            result=ns("curl","--noproxy","*","-4sS","--connect-timeout","8","--max-time","16",
                      "--retry","2","--retry-delay","1","--http1.1",
                      "--resolve",f"{host}:443:{address}","-o","/dev/null","-w","%{http_code} %{remote_ip}",
                      "-I","https://"+host+"/",timeout=55)
        status,remote=result.split()
        assert remote==address
        lan,wan=(syn_count(capture/(nic+".pcap"),address) for nic in ("lan","wan"))
        if lan<1 or (wan>0)!=(expected=="wan"):
            raise AssertionError(f"{host} expected {expected}, SYN on LAN={lan}, WAN={wan}")
        if expected=="vpn": wait(lambda: int(call(counter))>before,8)
        return dict(host=host,address=address,http=int(status),route=expected,lan_syn=lan,
                    wan_syn=wan,veth_tx_packets=int(call(counter))-before)


def check_host(host, direction, matched=None):
    ips=json.loads(ns(sys.executable,__file__,"dns",host))
    last=None
    for ip in ips[:3]:
        if matched:
            present=call(f':put [:len [/ip/firewall/address-list/find where list="{matched}" and address={ip} and dynamic=yes]]')
            if present=="0":
                # A bundled CIDR can already cover the answer before the FWD rule is used.
                rows=call(f':foreach r in=[/ip/firewall/address-list/find where list="{matched}" and dynamic=no] do={{ :put [/ip/firewall/address-list/get $r address] }}',timeout=120)
                if not any(ipaddress.ip_address(ip) in ipaddress.ip_network(row,strict=False) for row in rows.splitlines()):
                    raise AssertionError("DNS did not populate "+matched+" for "+host)
        try: return counted_request(host,ip,direction)
        except RuntimeError as exc: last=exc
    raise RuntimeError(host+": "+str(last))


def check_telegram():
    probe=check_host("api.telegram.org","vpn")
    networks=(Path(__file__).resolve().parents[1]/"cmd/panel/presets/telegram.txt").read_text().splitlines()
    assert any(ipaddress.ip_address(probe["address"]) in ipaddress.ip_network(row)
               for row in networks if row and ":" not in row)
    record("Telegram CIDR", **probe)


def empty():
    for menu, where in [("/container",""),("/container/envs",""),("/ip/dns/static",OWNER),("/ip/dns/forwarders",OWNER),
                        ("/ip/firewall/mangle",OWNER),("/ip/firewall/filter",OWNER),("/ip/firewall/nat",OWNER),
                        ("/routing/table",'name="sota-vpn"'),("/system/scheduler",OWNER),
                        ("/interface",'name="sota-link" or name="sota-veth0"'),("/disk",'slot="sota-work"'),
                        ("/file",'name="sota-vpn-layers" or name="sota-work"'),
                        ("/system/script",OWNER),("/ip/firewall/address-list",'list="sota-paused" or list="sota-direct" or list="sota-include"')]:
        if call(f":put [:len [{menu}/find"+(" where "+where if where else "")+"]]")!="0":
            raise RuntimeError("residual installation in "+menu)
    if call(':put [:len [/ip/firewall/filter/find where comment="base-fasttrack" and !disabled]]')!="1":
        raise AssertionError("baseline FastTrack rule missing or disabled")


def writes(baseline):
    from measure_writes import disk_counters
    from router import ssh_command
    empty()
    run_download("full","install")
    try:
        wait(lambda: ready() and full_probe()!=baseline, 900)
        for action in ("start","stop"):
            upload(CASES/"full"/("sota-"+action+".rsc"),"sota-work/check-"+action+".rsc")
        observer=subprocess.Popen([*ssh_command(reuse=False),
            ':for i from=1 to=2400 do={:put [/system/resource/get write-sect-since-reboot]; :delay 1s}'],
            stdout=subprocess.PIPE,bufsize=0)
        try:
            time.sleep(50)
            before=disk_counters(observer.stdout)
            began=time.monotonic()
            for _ in range(2):
                call("/import file-name=sota-work/check-stop.rsc")
                wait(lambda: full_probe()==baseline,65)
                call("/import file-name=sota-work/check-start.rsc")
                wait(lambda: ready() and full_probe()!=baseline, 900)
            host="speed.cloudflare.com"
            ip=json.loads(ns(sys.executable,__file__,"dns",host))[0]
            size=ns("curl","--noproxy","*","-4fsS","--resolve",f"{host}:443:{ip}","--max-time","80",
                    "-o","/dev/null","-w","%{size_download}",f"https://{host}/__down?bytes=2097152",timeout=85)
            assert size=="2097152"
            time.sleep(50)
            after=disk_counters(observer.stdout)
            sectors,amount,requests=(b-a for a,b in zip(before,after))
            record("storage",seconds=round(time.monotonic()-began,1),sectors=sectors,bytes=amount,
                   requests=requests,download_bytes=int(size),real_starts=2,real_stops=2)
            if (sectors,amount,requests)!=(0,0,0): raise AssertionError("guest disk writes in runtime window")
        finally:
            observer.terminate()
            try: observer.wait(timeout=5)
            except subprocess.TimeoutExpired: observer.kill();observer.wait()
    finally:
        run_download("full","remove")
        empty()


def execute(case, baseline):
    folder=CASES/case
    meta=json.loads((folder/"case.json").read_text())
    empty()
    if meta["services"]:
        # Reproduce clients resolving service names before enabling the VPN.
        for service in meta["services"]:
            if HOSTS[service]: ns(sys.executable,__file__,"dns",HOSTS[service][0])
    run_download(case,"check")
    try:
        run_download(case,"install")
        if case=="combined":
            wait(lambda: call(':put [/container/get '+BOX+' stopped]')=="true" and full_probe()==baseline,90)
            run_download(case,"start")
        wait(ready, 900)
        assert "connected" in run_download(case,"status")
        if case=="interface":
            assert full_probe()==baseline
            address="1.1.1.1"
            peer=call(':put [/interface/veth/get [find where name="sota-veth0"] address]').split("/")[0]
            call(f'/ip/route/add dst-address={address}/32 gateway={peer} comment=manual-client-test')
            try:
                record("administrator route",**counted_request("one.one.one.one",address,"vpn"))
                record("ordinary WAN",**counted_request("one.one.one.one","1.0.0.1","wan"))
            finally:
                call('/ip/route/remove [find where comment="manual-client-test"]')
        elif case.startswith("service-"):
            service,=meta["services"]
            rule_count=int(call(':put [:len [/ip/dns/static/find where address-list="sota-include"]]'))
            assert bool(rule_count)==bool(HOSTS[service])
            assert int(call(':put [:len [/ip/firewall/address-list/find where list="sota-include" and dynamic=no]]'))>0
            for host in HOSTS[service]:
                record("service",service=service,**check_host(host,"vpn","sota-include"))
            if service=="telegram": check_telegram()
            control=counted_request("one.one.one.one","1.0.0.1","wan")
            record("single preset",service=service,domain_rules=rule_count,control=control)
        elif case=="combined":
            for service in meta["services"]:
                if HOSTS[service]:
                    record("combined service",service=service,**check_host(HOSTS[service][0],"vpn","sota-include"))
            assert call(':put [:len [/ip/firewall/address-list/find where list="sota-include" and address="149.154.160.0/20"]]')=="1"
            check_telegram()
            record("CIDR",**counted_request("one.one.one.one","1.1.1.1","vpn"))
            record("unlisted",**counted_request("one.one.one.one","1.0.0.1","wan"))
            record("exception",**check_host("www.example.com","wan","sota-direct"))
            record("Russian bypass",**check_host("yandex.ru","wan","sota-direct"))
            reboot("clean-chr")
            wait(lambda: call(':put [/container/get '+BOX+' stopped]')=="true" and full_probe()==baseline,140)
            record("boot default off restores WAN")
        else:
            wait(lambda:full_probe()!=baseline, 900)
            record("transport",case=case,https_udp_dns=True)
            if case=="full" and os.environ.get("SOTA_EXTENDED_CHR", "1")=="1":
                run_download(case,"stop");wait(lambda:full_probe()==baseline,90)
                run_download(case,"start");wait(lambda:ready() and full_probe()!=baseline, 900)
                stun_ip=ns(sys.executable,"-c","import sys;sys.path.insert(0,sys.argv[1]);from egress_probe import stun_address;print(stun_address())",str(PROBE.parent))
                ipaddress.IPv4Address(stun_ip)
                call('/container/stop '+BOX)
                wait(lambda: call(':put [/container/get '+BOX+' stopped]')=="true",60)
                for expr in ["trace()", "stun_address()", f"stun({stun_ip!r})"]:
                    try: ns(sys.executable,"-c","import sys;sys.path.insert(0,sys.argv[1]);from egress_probe import *;"+expr,str(PROBE.parent))
                    except RuntimeError: pass
                    else: raise AssertionError("traffic escaped after unexpected container stop: "+expr)
                run_download(case,"start")
                wait(lambda: ready() and full_probe()!=baseline, 900)
                record("container outage blocks client, Start restores VPN")
                run_download(case,"stop")
                reboot("clean-chr")
                wait(lambda:ready() and full_probe()!=baseline, 900)
                assert call(':put [/disk/get [find where slot="sota-work"] type]')=="tmpfs"
                assert call(':put [/container/get '+BOX+' logging]')=="false"
                record("boot default on restores VPN",temporary_filesystem="tmpfs")
    finally:
        if call(':put [/system/script/find where name="sota-install-owner" and '+OWNER+']'):
            run_download(case,"remove")
        empty()
        wait(lambda:full_probe()==baseline,90)
        record("uninstall",case=case,wan_restored=True)


def main(cases):
    if call(':put [/system/identity/get name]')!="clean-chr" or not CASES.is_dir():
        raise RuntimeError("dedicated clean-chr instance and private cases required")
    baseline=full_probe()
    errors=[]
    for case in cases:
        record("begin",case=case)
        try:
            if case=="writes": writes(baseline)
            else: execute(case,baseline)
        except Exception as exc:
            frame=traceback.extract_tb(exc.__traceback__)[-1]
            record("failure",case=case,error=str(exc)[:220],at=f"{frame.name}:{frame.lineno}");errors.append(case)
    if errors: raise SystemExit("Failed cases: "+", ".join(errors))


def receive_cases(requested):
    from tempfile import TemporaryDirectory
    if CASES.exists():
        raise SystemExit("Choose a fresh lab directory for the browser cases")
    available={"full","combined","interface","vless","hysteria2",*["service-"+service for service in HOSTS]}
    expected=set(requested) if requested else available.copy()
    if not expected <= available: raise ValueError("unknown CHR case")
    with TemporaryDirectory(dir="/run") as staging:
        root=Path(staging)/"cases"
        root.mkdir(mode=0o700)
        for line in sys.stdin:
            item=json.loads(line)
            if item["name"] not in expected or set(item["scripts"])!={"check","install","start","stop","status","remove"}:
                raise ValueError("unexpected browser case")
            expected.remove(item["name"])
            folder=root/item["name"]
            folder.mkdir(mode=0o700)
            sums={}
            for action,script in item["scripts"].items():
                data=script.encode("utf-8")
                (folder/("sota-"+action+".rsc")).write_bytes(data)
                sums[action]=hashlib.sha256(data).hexdigest()
            (folder/"case.json").write_text(json.dumps(dict(services=item["services"],rules=item["rules"],checksums=sums)))
        if expected: raise ValueError("incomplete browser export")
        root.rename(CASES)


if __name__=="__main__":
    os.umask(0o077)
    if sys.argv[1:2]==["receive"]: receive_cases(sys.argv[2:])
    elif sys.argv[1:2]==["dns"]: print(json.dumps(dns_addresses(*sys.argv[2:])))
    else: main(sys.argv[1:] or ["full",*["service-"+service for service in HOSTS],"combined","interface","vless","hysteria2"])
