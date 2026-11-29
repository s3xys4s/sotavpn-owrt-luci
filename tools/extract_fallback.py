"""Extract Sota's Linux engine on Windows, macOS or Linux (Python 3.9+)."""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import re
import tarfile
import tempfile


def extract(package, output):
    if package.stat().st_size > 128 << 20:
        raise ValueError("package exceeds 128 MiB")
    with package.open("rb") as src:
        if src.read(8) != b"!<arch>\n":
            raise ValueError("expected Debian ar package")
        members = {}
        while head := src.read(60):
            if len(head) != 60 or head[58:] != b"`\n":
                raise ValueError("invalid ar header")
            name = head[:16].strip().rstrip(b"/").decode("ascii")
            size = int(head[48:58].strip())
            if name in members or size < 0 or src.tell() + size > package.stat().st_size:
                raise ValueError("invalid ar member")
            members[name] = (src.tell(), size)
            src.seek(size + size % 2, 1)
        def member(name):
            pos, size = members[name]
            src.seek(pos)
            return io.BytesIO(src.read(size))
        if member("debian-binary").read() != b"2.0\n":
            raise ValueError("invalid Debian version")
        with tarfile.open(fileobj=member("control.tar.gz"), mode="r:gz") as control:
            records = {i.name.removeprefix("./"): control.extractfile(i).read()
                       for i in control if i.name.removeprefix("./") in ("control","md5sums")
                       and i.isfile() and i.size < 512 << 10}
        fields = dict(line.split(": ",1) for line in records["control"].decode().splitlines() if ": " in line)
        arch, version = fields["Architecture"], fields["Version"]
        if fields["Package"] != "sotavpn" or arch not in ("arm64","amd64") or not re.fullmatch(r"\d+\.\d+\.\d+\+[1-9]\d*",version):
            raise ValueError("unsupported package metadata")
        output.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=output) as temp:
            path = Path(temp)/"kittend"
            target = "usr/libexec/sota-connect/kittend"
            with tarfile.open(fileobj=member("data.tar.gz"), mode="r|gz") as data:
                for item in data:
                    if item.offset_data + item.size > 320 << 20:
                        raise ValueError("archive too large")
                    if item.name.removeprefix("./") != target:
                        continue
                    if path.exists() or not item.isfile() or not 0 < item.size <= 96 << 20:
                        raise ValueError("invalid engine entry")
                    with path.open("xb") as out:
                        stream = data.extractfile(item)
                        while chunk := stream.read(1 << 20):
                            out.write(chunk)
            binary=path.read_bytes()
            if binary[:6] != b"\x7fELF\x02\x01" or int.from_bytes(binary[18:20],"little") != {"arm64":183,"amd64":62}[arch]:
                raise ValueError("wrong engine architecture")
            md=hashlib.md5(binary).hexdigest()
            if not any(line.split() in ([md,target],[md,"./"+target]) for line in records["md5sums"].decode().splitlines()):
                raise ValueError("engine checksum mismatch")
            info={"version":version,"architecture":arch,"core_sha256":hashlib.sha256(binary).hexdigest()}
            metadata=Path(temp)/"release.json"
            metadata.write_text(json.dumps(info,indent=2)+"\n",encoding="utf-8")
            path.chmod(0o755)
            os.replace(metadata,output/"release.json")
            os.replace(path,output/"kittend")
            return info


if __name__ == "__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("package",type=Path)
    p.add_argument("--output",type=Path,required=True)
    args=p.parse_args()
    try:
        print(json.dumps(extract(args.package,args.output)))
    except (OSError,ValueError,KeyError,tarfile.TarError) as err:
        p.exit(1,str(err)+"\n")
