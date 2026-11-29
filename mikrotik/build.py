"""Build a single-layer RouterOS OCI archive with the native Linux runtime libraries."""
import hashlib
import os
from pathlib import Path
import platform
import re
import subprocess
import sys
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "tools"))
from build_oci import encoded, layer, manifest

ARCHES = {"aarch64": "arm64", "x86_64": "amd64"}


def build():
    arch = ARCHES[platform.machine()]
    output = ROOT / "build" / "mikrotik"
    output.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output) as stage:
        tmp = Path(stage)
        binary = tmp / "sota"
        subprocess.run(["go", "build", "-buildvcs=false", "-trimpath", "-ldflags=-s -w", "-o", binary, "./cmd/mikrotik"], cwd=ROOT,
                       env={**os.environ, "CGO_ENABLED":"0", "GOOS":"linux", "GOARCH":arch}, check=True)
        certs = sorted(Path("/usr/share/ca-certificates/mozilla").glob("*.crt"))
        if not certs: raise RuntimeError("install the distribution ca-certificates package")
        files = {"sota":(binary.read_bytes(),0o755),
                 "etc/ssl/certs/ca-certificates.crt":(b"".join(p.read_bytes().rstrip()+b"\n" for p in certs),0o444),
                 "etc/resolv.conf":(b"",0o644), "etc/passwd":(b"root:x:0:0:root:/:/sota\n",0o644)}
        for name in ("/sbin/ip","/usr/sbin/nft","/usr/bin/ping"):
            files[name[1:]] = (Path(name).read_bytes(),0o755)
            deps = subprocess.check_output(["ldd", name], text=True)
            if "not found" in deps: raise ValueError("missing native dependency of "+name)
            for p in re.findall(r"(/[^\s()]+)\s+\(0x", deps):
                files[p.lstrip("/")] = (Path(p).read_bytes(),0o755)
        dirs = {"import":0o700, "fallback":0o700, "run":0o755, "run/sota-core":0o700, "dev":0o755, "dev/shm":0o1777, "tmp":0o1777, "proc":0o555, "sys":0o555}
        for p in files:
            for parent in Path(p).parents:
                if str(parent)!=".": dirs.setdefault(str(parent),0o755)
        layout = tmp/"image"
        (layout/"blobs/sha256").mkdir(parents=True)
        runtime = layer(layout, files, dirs, {"sota-ctl": "sota"})
        desc = manifest(layout,[runtime],{"Entrypoint":["/sota"],"Env":["PATH=/usr/sbin:/usr/bin:/sbin:/bin"]},arch=arch)
        desc["annotations"]={"org.opencontainers.image.ref.name":"sota-gateway:routeros-"+arch}
        (layout/"index.json").write_bytes(encoded({"schemaVersion":2,"manifests":[desc]}))
        (layout/"oci-layout").write_bytes(encoded({"imageLayoutVersion":"1.0.0"}))
        archive = tmp/"image.tar"
        # Pin tar metadata so identical inputs reuse the same RouterOS root directory.
        with tarfile.open(archive, "w", format=tarfile.USTAR_FORMAT) as tar:
            for path in sorted(layout.rglob("*")):
                item = tarfile.TarInfo(path.relative_to(layout).as_posix())
                if path.is_dir():
                    item.type, item.mode = tarfile.DIRTYPE, 0o755
                    tar.addfile(item)
                else:
                    item.mode, item.size = 0o644, path.stat().st_size
                    with path.open("rb") as src:
                        tar.addfile(item, src)
        target = output/f"sota-routeros-{arch}.tar"
        archive.replace(target)
        print(target, hashlib.sha256(target.read_bytes()).hexdigest())


if __name__=="__main__": build()
