"""Exercise a separate LAN client; start and finish with the lab VPN selected."""
import ipaddress
import json
import os
from pathlib import Path
import subprocess
import sys
import time

from deploy import SELECT, boot_enabled, call, runtime_enabled, start, status, stop
from router import reboot, wait

PROBE = Path(__file__).resolve().parents[1]/"tools/egress_probe.py"


def probe():
    result = subprocess.run(["ip","netns","exec","sota-chr-client",sys.executable,PROBE],
                            capture_output=True,text=True,timeout=28)
    if result.returncode: raise RuntimeError("client HTTPS, UDP/STUN or DNS failed")
    record=json.loads(result.stdout)
    if record["tcp"]!=record["udp"] or not ipaddress.ip_address(record["tcp"]).is_global:
        raise RuntimeError("client TCP and UDP exits differ")
    return record["tcp"]


def assert_outage(stun_ip):
    # Run each probe separately so a failing TCP request cannot mask a UDP leak.
    tests = ["trace()", f"stun({stun_ip!r})", "stun_address()"]
    for expr in tests:
        code = "from egress_probe import *\n" + expr
        r=subprocess.run(["ip","netns","exec","sota-chr-client",sys.executable,"-c",code],
                         cwd=PROBE.parent,stdin=subprocess.DEVNULL,capture_output=True,timeout=15)
        if r.returncode==0: raise AssertionError("client traffic escaped the stopped container")
        if b"TimeoutError" not in r.stderr and b"OSError" not in r.stderr and b"unreachable" not in r.stderr and b"ConnectionRefusedError" not in r.stderr:
            raise RuntimeError("unexpected error in outage probe")

def test():
    autostart = boot_enabled()
    stop()
    wan=probe()
    print("PASS Stop restores direct LAN HTTPS, UDP and DNS",flush=True)
    def vpn():
        ip=probe()
        expected=os.getenv("SOTA_EXPECT_EGRESS")
        return ip!=wan and (not expected or ipaddress.ip_address(ip) in ipaddress.ip_network(expected,strict=False))
    start()
    wait(vpn, 900)
    print("PASS client HTTPS and UDP share a VPN IP distinct from WAN; DNS resolves",flush=True)
    stun_ip=subprocess.check_output(["ip","netns","exec","sota-chr-client",sys.executable,"-c",
                                     "from egress_probe import stun_address;print(stun_address())"],cwd=PROBE.parent,text=True).strip()
    ipaddress.IPv4Address(stun_ip)
    call("/container/stop "+SELECT)
    wait(lambda: status()=="stopped",60)
    try:
        assert_outage(stun_ip)
    finally:
        start()
    wait(vpn, 900)
    print("PASS an unavailable gateway does not fall back to WAN",flush=True)
    for previous in ("Start", "Stop"):
        if previous == "Stop":
            stop()
            wait(lambda: not runtime_enabled() and probe() == wan, 90)
        reboot()
        if autostart:
            wait(lambda: runtime_enabled() and status()=="running" and vpn(), 900)
        else:
            wait(lambda: not runtime_enabled() and status()=="stopped" and probe()==wan, 150)
        print(f"PASS reboot after {previous} applies SOTA_AUTOSTART={int(autostart)}",flush=True)
    start()
    wait(vpn, 900)
    print("PASS final Start restores the tunnel",flush=True)


if __name__=="__main__": test()
