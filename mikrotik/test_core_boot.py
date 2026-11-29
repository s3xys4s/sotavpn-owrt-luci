"""Measure a cold CDN download and VPN startup on the dedicated SDK CHR."""
import json
import time

from deploy import SELECT, start, stop
from measure_writes import system_disk_counters
from router import call, wait
from test_lab import probe


def counters():
    # The status poll and both samples share the SDK's active SSH transport.
    sectors = int(call(":put [/system/resource/get write-sect-since-reboot]"))
    return sectors, *system_disk_counters()


def measure():
    if call(":put [/system/identity/get name]") != "sota-sdk":
        raise RuntimeError("dedicated SDK router required")
    try:
        stop()
        wan = probe()
        # Let RouterOS finish any outstanding installation and SSH login writes.
        time.sleep(45)
        before = counters()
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
        after = counters()
        sectors, written, operations = (b - a for a, b in zip(before, after))
        print(json.dumps(dict(engine=active, startup_and_probe_seconds=ready,
            observed_seconds=round(time.monotonic()-began,1), sectors=sectors,
            disk_bytes=written, disk_operations=operations), indent=2), flush=True)
        if any((sectors, written, operations)):
            raise RuntimeError("CHR system disk changed during the cold start")
    finally:
        start()


if __name__ == "__main__":
    measure()
