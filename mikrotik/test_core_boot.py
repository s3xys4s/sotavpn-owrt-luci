"""Measure a cold CDN download and VPN startup on the dedicated SDK CHR."""
import json
import subprocess
import time

from deploy import SELECT, start, stop
from measure_writes import disk_counters
from router import call, ssh_command, wait
from test_lab import probe


def measure():
    if call(":put [/system/identity/get name]") != "sota-sdk":
        raise RuntimeError("dedicated SDK router required")
    observer = subprocess.Popen(
        [*ssh_command(reuse=False), ':for i from=1 to=1500 do={:put [/system/resource/get write-sect-since-reboot]; :delay 1s}'],
        stdout=subprocess.PIPE, bufsize=0)
    try:
        stop()
        wan = probe()
        # Let RouterOS finish any outstanding installation and SSH login writes.
        time.sleep(45)
        before = disk_counters(observer.stdout)
        began = time.monotonic()
        start()
        def connected():
            return call('/container/shell ' + SELECT + ' cmd="/sota status" no-sh') == "connected"
        wait(connected, 1200)
        active = call('/container/shell ' + SELECT + ' cmd="/sota core-status" no-sh')
        if not active.startswith("RAM ") or probe() == wan:
            raise RuntimeError("downloaded engine and distinct HTTPS/UDP egress required")
        ready = round(time.monotonic() - began, 1)
        time.sleep(45)
        after = disk_counters(observer.stdout)
        sectors, written, operations = (b - a for a, b in zip(before, after))
        print(json.dumps(dict(engine=active, startup_and_probe_seconds=ready,
            observed_seconds=round(time.monotonic()-began,1), sectors=sectors,
            disk_bytes=written, disk_operations=operations), indent=2), flush=True)
        if any((sectors, written, operations)):
            raise RuntimeError("CHR system disk changed during the cold start")
    finally:
        observer.terminate()
        observer.wait(timeout=10)
        start()


if __name__ == "__main__":
    measure()
