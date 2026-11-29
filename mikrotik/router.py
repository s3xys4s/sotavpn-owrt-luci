"""Manage only the dedicated CHR guest through its private serial socket and SSH port."""
import argparse
import contextlib
import functools
import http.server
import os
from pathlib import Path
import re
import secrets
import select
import socket
import subprocess
import sys
import tempfile
import threading
import time

LAB = Path(os.environ.get("LAB_DIR", "/var/lib/sota-chr-sdk")).resolve()
PORT = int(os.environ.get("CHR_SSH_PORT", "22361"))
CLIENT = "192.0.2.10"
CONTAINER = "172.29.62.2"
VERSION = "7.24.6"


def ssh_command(*, reuse=True):
    # Each fresh RouterOS SSH login can dirty the system disk even for :put.
    # Reuse the authenticated transport for SDK calls during an admin session.
    control = LAB / "ssh-control"
    multiplex = ["-S", str(control), "-o", "ControlMaster=auto", "-o", "ControlPersist=10m"]
    if not reuse or len(os.fsencode(control)) > 85:  # OpenSSH appends a temporary socket suffix.
        multiplex = ["-S", "none"]
    return ["ssh", "-nT", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "ConnectTimeout=5",
            "-o", "StrictHostKeyChecking=accept-new", "-o", f"UserKnownHostsFile={LAB}/known_hosts",
            *multiplex, "-i", str(LAB / "admin_ed25519"), "-p", str(PORT), "admin@127.0.0.1"]


def call(cmd, *, timeout=50):
    result = subprocess.run([*ssh_command(), cmd], capture_output=True, text=True, timeout=timeout)
    msg = result.stdout.strip()
    if result.returncode or re.search(r"(?im)^(failure:|bad command name|expected end of command|syntax error|input does not match|invalid value)", msg):
        # Commands may contain credentials. Avoid both the command and its echoed arguments.
        raise RuntimeError("RouterOS command failed: " + (msg.split(":")[0][:35] if msg else "SSH unavailable"))
    return msg


def wait(check, seconds=100):
    end = time.monotonic() + seconds
    while True:
        try:
            if check():
                return
        except (RuntimeError, OSError, subprocess.TimeoutExpired):
            pass
        if time.monotonic() >= end:
            raise RuntimeError("Timed out waiting for " + check.__name__)
        time.sleep(2)


class Handler(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *_): pass


@contextlib.contextmanager
def share(path):
    # Expose this one file to the user-mode WAN of the local VM.
    with tempfile.TemporaryDirectory(dir=LAB) as directory:
        Path(directory, "artifact").symlink_to(path.resolve())
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), functools.partial(Handler, directory=directory))
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try: yield f"http://10.0.2.2:{server.server_port}/artifact"
        finally:
            server.shutdown()
            server.server_close()
            thread.join()


def bootstrap():
    import pexpect
    from pexpect.fdpexpect import fdspawn
    key = LAB / "admin_ed25519"
    if key.exists() and (LAB / "known_hosts").exists():
        try:
            wait(lambda: call(":put [/system identity get name]") == "sota-sdk", 100)
            return
        except RuntimeError:
            pass  # An interrupted first setup may still require the serial console.
    if not key.exists():
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key], check=True)
    password = LAB / "admin.password"
    if not password.exists():
        with password.open("x") as f:
            os.fchmod(f.fileno(), 0o600)
            f.write(secrets.token_hex(20))
    pw = password.read_text().strip()
    with socket.socket(socket.AF_UNIX) as sock:
        sock.connect(str(LAB / "vm/serial"))
        console = fdspawn(sock.fileno(), encoding="utf-8", codec_errors="replace", timeout=15)
        send = lambda s: console.send(s + "\r")
        prompt = r"\[admin@[^\]\r\n]+\][^>\r\n]*>"
        send("")
        attempted_blank = False
        for _ in range(50):
            try:
                pos = console.expect([prompt, r"(?i)(?:repeat )?new password[>:]", r"(?i)\[y/n\]",
                                      r"(?i)login:\s*", r"(?i)password:\s*"], timeout=4)
            except pexpect.TIMEOUT:
                send("")
                continue
            if pos == 0: break
            if pos == 1: send(pw)
            elif pos == 2: send("n")
            elif pos == 3: send("admin+ct")
            else:
                send(pw if attempted_blank else "")
                attempted_blank = True
        else: raise RuntimeError("CHR serial login did not complete")
        def command(line):
            # Split the marker in the submitted text so a terminal echo or
            # RouterOS prompt redraw cannot acknowledge an unexecuted command.
            token = secrets.token_hex(5)
            send(f':do {{{line}}} on-error={{:put ("{token}"."ERR")}}; :put ("{token}"."OK")')
            if console.expect_exact([token + "OK", token + "ERR"], timeout=40) != 0:
                raise RuntimeError("CHR serial setup command failed")
            console.expect(prompt, timeout=15)
        command("/system identity set name=sota-sdk")
        public = " ".join(key.with_suffix(".pub").read_text().split()[:2])
        if not re.fullmatch(r"ssh-ed25519 [A-Za-z0-9+/=]+", public):
            raise RuntimeError("invalid lab public key")
        command('/file/remove [find where name="sdk-admin.pub"]')
        command(f'/file/add name=sdk-admin.pub type=file contents="{public}"')
        # Changing the authenticated user's keys may interrupt this CLI command.
        # A successful key-authenticated SSH request confirms the import.
        send("/user ssh-keys import public-key-file=sdk-admin.pub user=admin")
        wait(lambda: call(":put [/system identity get name]") == "sota-sdk", 70)
        send("/quit")
    call('/file/remove [find where name="sdk-admin.pub"]')
    print("CHR serial bootstrap and SSH ready", flush=True)


def reboot(expected_identity="sota-sdk"):
    # A RouterOS script global lives in RAM. Prove a new boot even if SSH
    # remained reachable briefly while the old instance was shutting down.
    marker = secrets.token_hex(12)
    call(f':global sotaSdkBootMarker "{marker}"')
    query = f':global sotaSdkBootMarker; :put ($sotaSdkBootMarker="{marker}")'
    if call(query) != "true": raise RuntimeError("cannot set volatile boot marker")
    call(':execute {:delay 1s; /system reboot}')
    wait(lambda: call(query) == "false" and call(":put [/system identity get name]") == expected_identity, 150)


def prepare():
    bootstrap()
    def wan_ready():
        call(':if ([:len [/ip dhcp-client find where interface=ether1]]=0) do={/ip dhcp-client add interface=ether1 disabled=no}')
        return call(':put [/ip dhcp-client get [find where interface=ether1] status]') == "bound"
    wait(wan_ready, 70)
    call(':if ([:len [/ip address find where address="192.0.2.1/24"]]=0) do={/ip address add address=192.0.2.1/24 interface=ether2}')
    call(':if ([:len [/ip firewall nat find where comment="sota-sdk-wan"]]=0) do={/ip firewall nat add chain=srcnat out-interface=ether1 action=masquerade comment=sota-sdk-wan}')
    native = call(":put [/system resource get architecture-name]")
    if not call(':put [/system package find where name="container"]'):
        suffix = "-arm64" if native == "arm64" else ""
        name = f"container-{VERSION}{suffix}.npk"
        path = LAB / "downloads" / name
        if not path.exists():
            subprocess.run(["curl","-fLsS","--retry","2",f"https://download.mikrotik.com/routeros/{VERSION}/{name}","-o",path.with_suffix(".part")],check=True)
            path.with_suffix(".part").replace(path)
        import hashlib
        expected = {"arm64":"b107709c9d5268bdc1abad0aeecfe57dcd2e52bf540080004909aabaa3e949c8",
                    "x86_64":"4f49e7c6a359e8a930422a00c6a687d9ed3002213e51e16ccdfc8d46bbefda8f"}
        if hashlib.sha256(path.read_bytes()).hexdigest()!=expected.get(native):
            raise RuntimeError("unexpected Container package checksum")
        with share(path) as url:
            call(f'/tool fetch url="{url}" dst-path="{name}"',timeout=120)
        reboot()
        if not call(':put [/system package find where name="container"]'): raise RuntimeError("Container package installation failed")
    if call(":put [/system device-mode get container]") != "true":
        script=Path(__file__).with_name("lab-vm.sh")
        # RouterOS keeps this command open until power is cut. Disconnecting
        # early can cancel the confirmation on a factory CHR.
        request=subprocess.Popen([*ssh_command(reuse=False),"/system/device-mode/update container=yes"],
                                 stdout=subprocess.PIPE,stderr=subprocess.DEVNULL)
        try:
            if not select.select([request.stdout],[],[],20)[0] or b"turn off power" not in request.stdout.readline():
                raise RuntimeError("CHR did not request a cold power cycle")
            time.sleep(12)
            subprocess.run(["sh",script,"power-off"],check=True)
        finally:
            if request.poll() is None: request.terminate()
            request.wait(timeout=10)
        time.sleep(4)
        subprocess.run(["sh",script,"up"],check=True)
        wait(lambda: call(":put [/system device-mode get container]")=="true", 150)
    print("CHR container package and device mode ready",flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("operation", choices=["bootstrap", "prepare", "info", "shutdown"])
    args = parser.parse_args()
    os.umask(0o077)
    if args.operation == "bootstrap": bootstrap()
    elif args.operation == "prepare": prepare()
    elif args.operation == "shutdown":
        if (LAB/"network.owner").exists() and (LAB/"vm/monitor").exists():
            if call(":put [/system identity get name]")!="sota-sdk": raise RuntimeError("unexpected guest")
            call(':execute {:delay 1s; /system shutdown}')
            wait(lambda: not (LAB/"vm/monitor").exists(), 40)
    else: print(call("/system resource print"))
