"""Packages built binaries into release archives under dist/.

    python scripts/package.py

Expects build/<platform>-<arch>/ folders produced by build.sh. Each archive holds the
binaries, the installer for that system, the icon, the README and the licence.
SHA256SUMS.txt lists the archives' checksums; publish it with them.
"""
import hashlib
import os
import tarfile
import zipfile
from pathlib import Path

root = Path(__file__).resolve().parent.parent
build, dist = root / "build", root / "dist"
dist.mkdir(exist_ok=True)

common = [root / "assets" / "icast.png", root / "README.md", root / "LICENSE"]

for target in sorted(p for p in build.iterdir() if p.is_dir()):
    platform = target.name.split("-")[0]
    name = f"iCast-{target.name}"
    files = sorted(f for f in target.iterdir() if f.is_file())
    if platform == "windows":
        files.append(root / "install.ps1")
        out = dist / f"{name}.zip"
        with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
            for f in files + common:
                if f.exists():
                    z.write(f, f"{name}/{f.name}")
    else:
        files.append(root / "install.sh")
        out = dist / f"{name}.tar.gz"
        with tarfile.open(out, "w:gz") as t:
            for f in files + common:
                if not f.exists():
                    continue
                info = t.gettarinfo(str(f), f"{name}/{f.name}")
                info.mode = 0o755 if f.name in ("icast", "install.sh") else 0o644
                info.uid = info.gid = 0
                info.uname = info.gname = ""
                with open(f, "rb") as fh:
                    t.addfile(info, fh)
    print(f"{out.relative_to(root)}  {os.path.getsize(out) // 1024} KB")

# Checksums for the installers to verify downloads against.
sums = []
for f in sorted(dist.iterdir()):
    if f.name != "SHA256SUMS.txt":
        sums.append(f"{hashlib.sha256(f.read_bytes()).hexdigest()}  {f.name}")
# Unix line endings on every system, so the macOS / Linux installer can parse it.
(dist / "SHA256SUMS.txt").write_text("\n".join(sums) + "\n", newline="\n")
print("dist/SHA256SUMS.txt")
