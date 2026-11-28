"""Read the installed routing catalog using the LuCI session and its chunked RPC."""
import base64
import http.cookiejar
import json
import sys
import urllib.request

origin, cookies = sys.argv[1:]
jar = http.cookiejar.MozillaCookieJar(cookies)
# curl writes expiry 0 for session cookies. The live rpcd session enforces expiry.
jar.load(ignore_discard=True, ignore_expires=True)
session = next(c.value for c in jar if c.name in ("sysauth_http", "sysauth"))


def call(method, params):
    request = urllib.request.Request(
        origin + "/ubus",
        data=json.dumps({"jsonrpc": "2.0", "id": 1, "method": "call",
                         "params": [session, "sota", method, params]}).encode(),
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, timeout=10) as response:
        reply = json.load(response)
    assert "error" not in reply and reply["result"][0] == 0, (method, reply)
    return reply["result"][1]["data"]


document = bytearray()
revision = ""
while True:
    part = call("readpart", {"revision": revision, "offset": len(document)})
    assert part["revision"] and (not revision or revision == part["revision"])
    revision = part["revision"]
    chunk = base64.b64decode(part["chunk"], validate=True)
    assert chunk and len(document) + len(chunk) <= part["size"]
    document.extend(chunk)
    if len(document) == part["size"]:
        break

network = json.loads(document)
assert network["revision"] == revision
expected = {"https://iplist.opencck.org/?format=text&data=" + kind + "&site=chatgpt.com": kind
            for kind in ("domains", "cidr4")}
presets = [p for p in network["catalog"] if p["name"] == "ChatGPT"]
assert len(presets) == 2 and {p["url"]: p["kind"] for p in presets} == expected
for url in expected:
    assert network["sources"].count(url) == 1
    assert url not in network["exceptions"]["sources"]
core = call("status", {})["core"]
assert core["core_version"].startswith("kittencore/") and core["update"]["running"] is False
pings = call("serverPings", {})
assert pings == {"running": False, "servers": {}}
assert call("latency", {})["status"] == "disconnected"
assert call("refreshStatus", {})["running"] is False
print("PASS authenticated LuCI RPC, installed ChatGPT domain and CIDR presets, idle diagnostics and refresh status")
