"""Measure writes on the dedicated CHR. Run as root on its Linux host."""
import argparse
import json
import os
from pathlib import Path
import re
import select
import socket
import subprocess
import sys
import time

from deploy import configuration, same_environment, start, status, stop
from router import LAB, call, ssh_command, wait
from test_lab import probe


def disk_counters(stream):
    # Use one observer throughout. A new admin login at each boundary can itself
    # dirty the guest disk, which would contaminate a zero-write measurement.
    while select.select([stream], [], [], 0)[0]:
        if not stream.readline():
            raise RuntimeError("RouterOS observer disconnected")
    if not select.select([stream], [], [], 8)[0]:
        raise RuntimeError("RouterOS sector sample timed out")
    return int(stream.readline()), *system_disk_counters()


def system_disk_counters():
    with socket.socket(socket.AF_UNIX) as monitor:
        monitor.settimeout(5)
        monitor.connect(str(LAB / "vm/monitor"))

        def reply():
            data = b""
            while b"(qemu)" not in data:
                chunk = monitor.recv(4096)
                if not chunk:
                    raise RuntimeError("QEMU monitor closed")
                data += chunk
            return data

        reply()
        monitor.sendall(b"info blockstats\r\n")
        drive = re.search(rb"virtio0: ([^\r\n]+)", reply())
        if not drive:
            raise RuntimeError("CHR system disk counters unavailable")
        stats = dict(re.findall(rb"(\w+)=(\d+)", drive[1]))
    return int(stats[b"wr_bytes"]), int(stats[b"wr_operations"])


def traffic():
    host = "speed.cloudflare.com"
    address = socket.getaddrinfo(host, 443, socket.AF_INET, socket.SOCK_STREAM)[0][4][0]
    size = 2 * 1024 * 1024
    base = ["ip", "netns", "exec", "sota-chr-client", "curl", "-fsS", "--noproxy", "*",
            "-4", "--http1.1", "--resolve", f"{host}:443:{address}", "--max-time", "60",
            "-o", "/dev/null", "-w", "%{http_code} %{size_download} %{size_upload}"]
    for _ in range(3):
        for direction in ("down", "up"):
            upload = direction == "up"
            args = ["-H", "Expect:", "-H", "Content-Type: application/octet-stream",
                    "--data-binary", "@-"] if upload else []
            url = f"https://{host}/__{direction}?bytes={size}&nonce={time.time_ns()}"
            result = subprocess.run([*base, *args, url], input=os.urandom(size) if upload else None,
                                    capture_output=True, timeout=65, check=True)
            code, received, sent = result.stdout.split()
            if code != b"200" or int(sent if upload else received) != size:
                raise RuntimeError("incomplete HTTPS transfer")


def run(controls_only):
    if call(":put [/system identity get name]") != "sota-sdk" or status() != "running":
        raise RuntimeError("start the SDK lab VPN before measuring")
    check_deploy = any(os.environ.get(k) for k in ("SOTA_ENV_FILE", "SOTA_ACCESS_KEY", "SOTA_PROFILE_JSON"))
    if check_deploy and not same_environment(configuration()):
        raise RuntimeError("deploy inputs differ from the running lab")
    results = {}

    def measure(name, action, drain=45):
        before = disk_counters(observer.stdout)
        began = time.monotonic()
        action()
        time.sleep(drain)
        after = disk_counters(observer.stdout)
        sectors, written, requests = (b - a for a, b in zip(before, after))
        if min(sectors, written, requests) < 0:
            raise RuntimeError("disk counters reset during measurement")
        row = dict(seconds=round(time.monotonic() - began, 2), sectors=sectors,
                   bytes=written, requests=requests)
        results[name] = row
        print(name, row, file=sys.stderr, flush=True)

    def repeat(command):
        for _ in range(3):
            command()

    observer = subprocess.Popen(
        [*ssh_command(reuse=False), ':for i from=1 to=3600 do={:put [/system/resource/get write-sect-since-reboot]; :delay 1s}'],
        stdout=subprocess.PIPE, bufsize=0,
    )
    try:
        stop()
        wan = probe()
        start()

        def vpn():
            return probe() != wan

        def cycles():
            for i in range(3):
                start()
                wait(vpn, 900)
                if i < 2:
                    stop()
                    wait(lambda: probe() == wan, 70)

        wait(vpn, 900)
        time.sleep(45)
        measure("three_redundant_starts", lambda: repeat(start))
        if not controls_only:
            measure("vpn_12_MiB", traffic)
        measure("runtime_stop", stop)
        wait(lambda: probe() == wan, 90)
        measure("three_redundant_stops", lambda: repeat(stop))
        measure("three_starts_two_stops", cycles)
        if check_deploy:
            command = [sys.executable, Path(__file__).with_name("deploy.py"), "deploy"]
            measure("unchanged_deploy", lambda: subprocess.run(command, check=True, stdout=sys.stderr))
        if not controls_only:
            measure("vpn_idle", lambda: time.sleep(300), drain=0)
        if status() != "running" or not vpn():
            raise RuntimeError("final VPN check failed")
    finally:
        observer.terminate()
        try:
            observer.wait(timeout=5)
        except subprocess.TimeoutExpired:
            observer.kill()
            observer.wait()
        start()
    return results


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--controls-only", action="store_true",
                        help="skip the traffic and five-minute idle measurements")
    parser.add_argument("--require-zero", action="store_true",
                        help="fail if any measured phase writes to the CHR system disk")
    args = parser.parse_args()
    results = run(args.controls_only)
    print(json.dumps(results, indent=2))
    if args.require_zero:
        writes = [name for name, row in results.items()
                  if row["sectors"] or row["bytes"] or row["requests"]]
        if writes:
            sys.exit("CHR system disk writes observed during: " + ", ".join(writes))
