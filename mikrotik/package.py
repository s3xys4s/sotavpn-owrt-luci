"""Create the install and source ZIPs from an explicit list of public files."""
import hashlib
import io
import json
from pathlib import Path
import platform
import re
import sys
import tarfile
from zipfile import ZipFile, ZIP_DEFLATED

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "build/mikrotik"


def verify_image(archive):
    with tarfile.open(archive) as layout:
        def blob(ref):
            digest = ref["digest"].split(":")[1]
            data = layout.extractfile("blobs/sha256/" + digest).read()
            if len(data) != ref["size"] or hashlib.sha256(data).hexdigest() != digest:
                raise ValueError("invalid OCI blob")
            return data

        index = json.load(layout.extractfile("index.json"))
        for entry in index["manifests"]:
            manifest = json.loads(blob(entry))
            config = json.loads(blob(manifest["config"]))
            if config["config"]["Entrypoint"] != ["/sota"]:
                raise ValueError("unexpected container entrypoint")
            for ref in manifest["layers"]:
                with tarfile.open(fileobj=io.BytesIO(blob(ref)), mode="r:gz") as layer:
                    for item in layer:
                        name = Path(item.name).name.lower()
                        if "kittend" in name or name.endswith(".deb"):
                            raise ValueError("vendor artifact found in OCI layer: " + item.name)


def checksum(path):
    return hashlib.sha256(path.read_bytes()).hexdigest() + "  " + path.name + "\n"


def package(arch):
    archive = OUT / ("sota-routeros-" + arch + ".tar")
    verify_image(archive)
    html = ROOT / "docs/mikrotik-configurator.html"
    bundle = OUT / ("sota-mikrotik-" + arch + ".zip")
    scripts = []
    with ZipFile(bundle, "w", ZIP_DEFLATED) as z:
        sums = ""
        for path in (html, archive, ROOT / "docs/core-extractor.html", ROOT / "tools/extract_fallback.py"):
            z.write(path, path.name)
            sums += checksum(path)
        page = html.read_text(encoding="utf-8")
        for name in ("servers", "reconfigure"):
            match = re.search(r'<script type="text/plain" id="' + name + r'-rsc">(.*?)</script>', page, re.S)
            if not match:
                raise ValueError("missing RouterOS script: " + name)
            data = (match[1].strip() + "\n").encode("utf-8")
            filename = "sota-" + name + ".rsc"
            script = OUT / filename
            script.write_bytes(data)
            scripts.append(script)
            z.write(script, filename)
            sums += checksum(script)
        z.writestr("SHA256SUMS", sums)

    source = OUT / "sota-mikrotik-sdk-src.zip"
    patterns = (
        "go.mod", "Makefile", "cmd/mikrotik/*.go", "internal/core/*.go",
        "internal/profile/*.go", "internal/provider/*.go", "internal/deviceid/*.go", "internal/coreupdate/*.go",
        "internal/coreupdate/*.json", "mikrotik/*.py", "mikrotik/*.sh", "mikrotik/*.md",
        "mikrotik/benchmarks/*.md", "mikrotik/benchmarks/*.json", "docs/mikrotik-configurator.html", "docs/core-extractor.html", "tools/extract_fallback.py",
        "tools/sync-mikrotik-presets.mjs", "cmd/panel/presets/*.txt", "tools/build_oci.py", "tools/egress_probe.py", "tools/mikrotik_configurator_test.mjs",
        "tools/ci/mikrotik-chr-cases.mjs", "tools/ci/package.json", "tools/ci/package-lock.json",
    )
    with ZipFile(source, "w", ZIP_DEFLATED) as z:
        z.writestr("README.md", "# Sota Gateway for MikroTik\n\n[English](mikrotik/README.en.md) · [Русский](mikrotik/README.md)\n")
        for pattern in patterns:
            for path in sorted(ROOT.glob(pattern)):
                z.write(path, path.relative_to(ROOT).as_posix())
    (OUT / "SHA256SUMS").write_text("".join(checksum(p) for p in (archive, bundle, source, *scripts)), encoding="ascii")


if __name__ == "__main__":
    native = {"aarch64": "arm64", "x86_64": "amd64"}.get(platform.machine())
    arch = sys.argv[1] if len(sys.argv) == 2 else native
    if len(sys.argv) > 2 or arch not in ("arm64", "amd64"):
        sys.exit("usage: package.py [arm64|amd64]")
    package(arch)
