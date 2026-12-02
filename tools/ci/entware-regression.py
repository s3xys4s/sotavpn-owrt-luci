"""Exercise the installed IPK with genuine Entware processes and an offline VPN peer."""

import base64
import hashlib
import http.server
import json
import os
from pathlib import Path
import shutil
import socket
import socketserver
import ssl
import struct
import subprocess
import sys
import threading
import time
import urllib.request

ROOT = Path(sys.argv[1])
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from openwrt_doh_regression import question, response
from transit_fixture import net
from urllib.error import URLError

PANEL = "http://192.0.2.1:8088"
RUN = ROOT / "tmp/sota-entware"
CONTROL = "/opt/etc/init.d/S90sota"
UUID = "3a59b41c-c5c8-41cd-a1eb-67978279bb19"


def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def inside(*args, peer=None, **kwargs):
    cmd = [
        "chroot",
        str(ROOT),
        "/usr/bin/env",
        "PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin",
        *args,
    ]
    return run(*(net(peer, *cmd) if peer else cmd), **kwargs)


def rpc(method, **params):
    req = urllib.request.Request(
        PANEL + "/rpc",
        json.dumps(dict(jsonrpc="2.0", id=1, method=method, params=params)).encode(),
        {"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=70) as reply:
        row = json.load(reply)
    if "error" in row:
        raise RuntimeError(method + ": " + str(row["error"]["message"]))
    return row["result"]


def wait(check, timeout=20):
    end = time.monotonic() + timeout
    last = None
    while time.monotonic() < end:
        try:
            if check():
                return
        except (URLError, OSError, RuntimeError, subprocess.CalledProcessError) as err:
            last = err
        time.sleep(0.25)
    raise RuntimeError("timeout waiting for " + str(check)) from last


def peer(interface, prefix):
    proc = subprocess.Popen(["unshare", "--net", "sleep", "1800"])
    wait(lambda: os.readlink(f"/proc/{proc.pid}/ns/net") != os.readlink("/proc/self/ns/net"))
    run("ip", "link", "add", interface, "type", "veth", "peer", "name", "eth0", "netns", str(proc.pid))
    run("ip", "addr", "add", prefix + ".1/24", "dev", interface)
    run("ip", "link", "set", interface, "up")
    for args in [
        ("link", "set", "lo", "up"),
        ("link", "set", "eth0", "up"),
        ("addr", "add", prefix + ".2/24", "dev", "eth0"),
        ("route", "add", "default", "via", prefix + ".1"),
    ]:
        run(*net(proc.pid, "ip", *args))
    return proc.pid


def origins():
    ips = {"edge.site.test": "198.51.100.11", "direct.site.test": "198.51.100.12", "doh.test": "198.18.0.2"}

    def answers(data):
        return response(data, ips.get(question(data)[0], "198.51.100.19"))

    def udp(port):
        with socket.socket(type=socket.SOCK_DGRAM) as srv:
            srv.bind(("0.0.0.0", port))
            while True:
                data, client = srv.recvfrom(4096)
                srv.sendto(answers(data) if port == 53 else client[0].encode(), client)

    for port in (53, 15555):
        threading.Thread(target=udp, args=(port,), daemon=True).start()

    class TCPDNS(socketserver.StreamRequestHandler):
        def handle(self):
            while prefix := self.rfile.read(2):
                reply = answers(self.rfile.read(int.from_bytes(prefix, "big")))
                self.wfile.write(len(reply).to_bytes(2, "big") + reply)

    dns_tcp = socketserver.ThreadingTCPServer(("0.0.0.0", 53), TCPDNS)
    threading.Thread(target=dns_tcp.serve_forever, daemon=True).start()

    class HTTP(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path.startswith("/dns-query"):
                from urllib.parse import urlsplit, parse_qs

                body = answers(
                    base64.urlsafe_b64decode(parse_qs(urlsplit(self.path).query)["dns"][0] + "===")
                )
            elif self.path == "/rules":
                body = (ROOT / "tmp/fixture-rules").read_bytes()
            elif self.path == "/exceptions":
                body = b"198.51.100.15/32\n"
            else:
                body = self.client_address[0].encode()
            self.reply(body)

        def do_POST(self):
            self.reply(answers(self.rfile.read(int(self.headers["Content-Length"]))))

        def reply(self, body):
            if self.server.server_port == 4443:
                with (ROOT / "tmp/doh-queries").open("a") as out:
                    print("query", file=out)
            self.send_response(200)
            self.send_header(
                "Content-Type", "application/dns-message" if self.server.server_port == 4443 else "text/plain"
            )
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain(ROOT / "tmp/ca.pem", ROOT / "tmp/key.pem")

    class Server(http.server.ThreadingHTTPServer):
        def server_bind(self):
            socketserver.TCPServer.server_bind(self)
            self.server_name, self.server_port = self.server_address

    https = Server(("198.18.0.2", 4443), HTTP)
    https.socket = tls.wrap_socket(https.socket, server_side=True)
    threading.Thread(target=https.serve_forever, daemon=True).start()
    Server(("0.0.0.0", 8080), HTTP).serve_forever()


def client_dns(name):
    labels = b"".join(bytes([len(label)]) + label.encode() for label in name.split(".")) + b"\x00"
    msg = struct.pack("!6H", 12, 0x100, 1, 0, 0, 0) + labels + struct.pack("!HH", 1, 1)
    with socket.socket(type=socket.SOCK_DGRAM) as sock:
        sock.settimeout(4)
        sock.sendto(msg, ("192.0.2.1", 53))
        data = sock.recv(4096)
    assert data[3] & 15 == 0 and struct.unpack_from("!H", data, 6)[0] >= 1
    print(socket.inet_ntoa(data[-4:]))


def offline_update():
    # A locally pinned test release exercises the complete upload while offline.
    # The appended bytes change the digest while preserving the original ARM64 engine.
    tree = ROOT / "tmp/deb-fixture"
    payload = tree / "usr/libexec/sota-connect/kittend"
    payload.parent.mkdir(parents=True)
    shutil.copyfile(ROOT / "opt/libexec/sota/kittend", payload)
    with payload.open("ab") as out:
        out.write(b"Entware integration test\n")
    control = tree / "DEBIAN"
    control.mkdir()
    (control / "control").write_text(
        "Package: sotavpn\nVersion: 1.99.0+9999\nArchitecture: arm64\n"
        "Maintainer: Test <test@example.org>\nDescription: Offline regression fixture\n"
    )
    binary = payload.read_bytes()
    (control / "md5sums").write_text(hashlib.md5(binary).hexdigest() + "  usr/libexec/sota-connect/kittend\n")
    package = ROOT / "tmp/fixture.deb"
    run("dpkg-deb", "-Zgzip", "--build", tree, package)
    data = package.read_bytes()
    pin = ROOT / "opt/etc/sota/trusted-package-sha256"
    pin.write_text(hashlib.sha256(data).hexdigest())
    transfer = ""
    step = 128 * 1024
    for offset in range(0, len(data), step):
        chunk = data[offset : offset + step]
        result = rpc(
            "core.part",
            offset=offset,
            transfer=transfer,
            final=offset + len(chunk) == len(data),
            chunk=base64.b64encode(chunk).decode(),
        )
        transfer = result["transfer"]
    assert result["version"] == "1.99.0+9999"
    rpc("core.apply", transfer=transfer)
    pid = int((RUN / "core.pid").read_text())
    assert os.path.samefile(f"/proc/{pid}/exe", RUN / "kittend")
    assert hashlib.sha256((RUN / "kittend").read_bytes()).digest() == hashlib.sha256(binary).digest()
    pin.unlink()


def main():
    assert os.getpid() == 1 and os.geteuid() == 0
    run("mount", "-t", "proc", "proc", str(ROOT / "proc"))
    run("mount", "-t", "sysfs", "-o", "ro", "sysfs", str(ROOT / "sys"))
    run("ip", "link", "set", "lo", "up")
    lan = peer("br0", "192.0.2")
    wan = peer("wan0", "198.18.0")
    run(*net(wan, "ip", "addr", "add", "198.51.100.0/24", "dev", "lo"))
    # Each destination must be local to the independent echo server.
    run(*net(wan, "ip", "route", "replace", "local", "198.51.100.0/24", "dev", "lo", "table", "local"))
    run("ip", "route", "add", "default", "via", "198.18.0.2")
    Path("/proc/sys/net/ipv4/ip_forward").write_text("1")
    run(
        "openssl",
        "req",
        "-x509",
        "-newkey",
        "rsa:2048",
        "-nodes",
        "-days",
        "1",
        "-subj",
        "/CN=doh.test",
        "-addext",
        "subjectAltName=DNS:doh.test",
        "-keyout",
        ROOT / "tmp/key.pem",
        "-out",
        ROOT / "tmp/ca.pem",
        stderr=subprocess.DEVNULL,
    )
    ca = ROOT / "opt/etc/ssl/certs/ca-certificates.crt"
    with ca.open("ab") as out:
        out.write((ROOT / "tmp/ca.pem").read_bytes())
    (ROOT / "tmp/fixture-rules").write_text("198.51.100.21/32\n")
    subprocess.Popen(net(wan, sys.executable, __file__, str(ROOT), "origins"))
    wait(
        lambda: urllib.request.urlopen("http://198.18.0.2:8080/rules", timeout=2).read()
        == b"198.51.100.21/32\n"
    )
    cfg = {
        "inbounds": [
            {
                "type": "vless",
                "tag": "in",
                "listen": "198.18.0.2",
                "listen_port": 2443,
                "users": [{"uuid": UUID}],
            },
            {
                "type": "hysteria2",
                "tag": "quic",
                "listen": "198.18.0.2",
                "listen_port": 2444,
                "users": [{"password": "fixture-password"}],
                "tls": {"enabled": True, "certificate_path": "/tmp/ca.pem", "key_path": "/tmp/key.pem"},
            },
        ],
        "outbounds": [{"type": "direct", "tag": "direct"}],
    }
    (ROOT / "tmp/peer.json").write_text(json.dumps(cfg))
    subprocess.Popen(net(wan, "chroot", str(ROOT), "/opt/bin/sing-box", "run", "-c", "/tmp/peer.json"))
    inside("opkg", "install", "/tmp-package.ipk")
    wait(lambda: rpc("status")["core"]["core_responding"])
    assert json.load(urllib.request.urlopen(PANEL + "/backends"))["entware"]
    for asset in ("/", "/routing.js", "/i18n.js", "/core-upload.js", "/messages.json"):
        assert urllib.request.urlopen(PANEL + asset).status == 200
    before = rpc("network.get")
    assert len(before["sources"]) == 13 and before["exceptions"]["sources"]
    assert not before["enabled"] and before["device"] == "br0"
    hwid = rpc("status")["hwid"]
    assert len(hwid) == 64
    conf = dict(
        before,
        rules="198.51.100.10/32\n*.site.test",
        sources=["http://198.18.0.2:8080/rules"],
        files=[{"name": "import.txt", "text": "198.51.100.13/32"}],
        clients="192.0.2.2",
        dns="198.18.0.2",
        exceptions={
            "rules": "direct.site.test\n198.51.100.14/32",
            "sources": ["http://198.18.0.2:8080/exceptions"],
            "files": [{"name": "direct.txt", "text": "198.51.100.16/32"}],
        },
    )
    rpc("network.set", network=conf)
    profile = {
        "outbounds": [
            {"type": "vless", "tag": "proxy", "server": "198.18.0.2", "server_port": 2443, "uuid": UUID}
        ]
    }
    rpc("profile.import", profile=profile)
    rpc("tunnel.connect", protocol="vless")

    def origin(ip):
        return run(
            *net(lan, "curl", "--noproxy", "*", "-fsS", "--max-time", "6", "http://" + ip + ":8080/"),
            capture_output=True,
            text=True,
        ).stdout

    def resolve(host):
        return run(
            *net(lan, sys.executable, __file__, str(ROOT), "dns", host), capture_output=True, text=True
        ).stdout.strip()

    def through(ip):
        addr = origin(ip)
        assert addr.startswith("198.51.100.") or addr == "198.18.0.2", (ip, addr)

    def direct(ip):
        assert origin(ip) == "192.0.2.2", ip

    for ip in ("198.51.100.10", "198.51.100.13", "198.51.100.21"):
        through(ip)
    for ip in ("198.51.100.14", "198.51.100.25"):
        direct(ip)
    assert resolve("edge.site.test") == "198.51.100.11"
    through("198.51.100.11")
    assert resolve("direct.site.test") == "198.51.100.12"
    direct("198.51.100.12")

    def through_udp():
        addr = run(
            *net(lan, sys.executable, __file__, str(ROOT), "udp"), capture_output=True, text=True
        ).stdout.strip()
        assert addr.startswith("198."), addr

    through_udp()
    (ROOT / "tmp/fixture-rules").write_text("198.51.100.22/32\n")
    rpc("network.refresh")
    wait(lambda: "198.51.100.22" in (RUN / "listed.list").read_text())
    through("198.51.100.22")
    direct("198.51.100.21")
    rpc("network.set", network=dict(rpc("network.get"), doh_url="https://doh.test:4443/dns-query"))
    wait(
        lambda: resolve("fresh.site.test") == "198.51.100.19"
        and (ROOT / "tmp/doh-queries").stat().st_size > 0
    )
    inside("iptables", "-t", "mangle", "-D", "PREROUTING", "-j", "SOTA_CLASS")
    inside("/opt/etc/ndm/netfilter.d/90-sota.sh")
    through("198.51.100.10")
    rpc("tunnel.restart", protocol="auto")
    through("198.51.100.10")
    inside(CONTROL, "stop")
    direct("198.51.100.10")
    shutil.rmtree(RUN)  # Simulate the loss of tmpfs at reboot.
    inside(CONTROL, "start")
    wait(lambda: rpc("status")["core"]["core_state"] == 2, 45)
    through("198.51.100.10")
    old = int((RUN / "core.pid").read_text())
    os.kill(old, 9)
    wait(lambda: int((RUN / "core.pid").read_text()) != old and rpc("status")["core"]["core_state"] == 2, 50)
    through("198.51.100.10")
    rpc("tunnel.disconnect")
    direct("198.51.100.10")
    inside(CONTROL, "restart")
    wait(lambda: rpc("status")["core"]["core_responding"])
    assert not rpc("status")["want_tunnel"] and rpc("status")["hwid"] == hwid
    offline_update()
    quic = {
        "type": "hysteria2",
        "tag": "proxy",
        "server": "198.18.0.2",
        "server_port": 2444,
        "password": "fixture-password",
        "tls": {"enabled": True, "server_name": "doh.test", "certificate_path": "/tmp/ca.pem"},
    }
    rpc("profile.import", profile={"outbounds": [quic]})
    rpc("tunnel.connect", protocol="hysteria2")
    through("198.51.100.10")
    through_udp()
    rpc("network.set", network=dict(rpc("network.get"), rules="0.0.0.0/0"))
    through("198.51.100.25")
    for last in (14, 15, 16):
        direct(f"198.51.100.{last}")
    rpc("tunnel.disconnect")
    inside("opkg", "remove", "sota-entware")
    assert "21519" not in run("ip", "-4", "rule", "show", capture_output=True, text=True).stdout
    assert "sota_" not in inside("ipset", "list", "-n", capture_output=True, text=True).stdout
    direct("198.51.100.10")
    print(
        "PASS Entware IPK, web RPC, VLESS and Hysteria2 TCP/UDP, lists, DNS/DoH, offline update, cold start, crash recovery, Stop and uninstall",
        flush=True,
    )


if __name__ == "__main__":
    if sys.argv[2:3] == ["origins"]:
        origins()
    elif sys.argv[2:3] == ["dns"]:
        client_dns(sys.argv[3])
    elif sys.argv[2:3] == ["udp"]:
        with socket.socket(type=socket.SOCK_DGRAM) as s:
            s.settimeout(6)
            s.sendto(b"probe", ("198.51.100.10", 15555))
            print(s.recv(64).decode())
    else:
        main()
