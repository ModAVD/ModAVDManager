"""Stamp only a disposable copy of the manager sources; no Git refs or protocol changes."""
import argparse
import os
from pathlib import Path
import re


VERSION = r"(?:0|[1-9][0-9]{0,4})(?:\.(?:0|[1-9][0-9]{0,4})){2}"


def version_parts(version):
    if not re.fullmatch(VERSION, version) or any(int(v) > 65535 for v in version.split(".")):
        raise ValueError(f"invalid canonical three-part Windows resource version: {version!r}")
    return tuple(map(int, version.split(".")))


def prepare(source, version):
    version_parts(version)
    source = source.resolve(strict=True)
    target = source / "internal/buildinfo/buildinfo.go"
    if (not target.is_file() or target.resolve(strict=True) != target or target.stat().st_nlink != 1):
        raise ValueError("version target must be an unlinked regular file inside the disposable snapshot")
    old = target.read_bytes()
    old.decode("utf-8")  # reject a damaged checkout rather than normalizing it
    pat = rb'(?m)^var Version = "([0-9]+\.[0-9]+\.[0-9]+)"(?=\r?$)'
    if len(re.findall(rb"(?m)^\s*var\s+Version\b", old)) != 1 or len(re.findall(pat, old)) != 1:
        raise ValueError("expected exactly one canonical var Version in buildinfo.go")
    new = re.sub(pat, b'var Version = "' + version.encode("ascii") + b'"', old)
    # Preview packages also carry a normal version. Only tag builds and release retries are production.
    marker = rb"(?m)^const ReleaseBuild = false(?=\r?$)"
    if len(re.findall(marker, old)) != 1:
        raise ValueError("expected one development build marker in buildinfo.go")
    if os.environ.get("GITHUB_EVENT_NAME") in ("push", "workflow_dispatch"):
        new = re.sub(marker, b"const ReleaseBuild = true", new)
    target.write_bytes(new)
    if target.read_bytes() != new or re.findall(pat, new) != [version.encode("ascii")]:
        raise ValueError("version injection did not persist")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--version", required=True)
    args = parser.parse_args()
    prepare(args.source, args.version)
