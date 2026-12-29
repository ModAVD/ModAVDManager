"""Build and validate the native Windows/Linux manager component, never an emulator root."""
import argparse
from contextlib import contextmanager
import json
import os
from pathlib import Path
import platform
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import zipfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
from component_release import check_zip, commit_for, filehash, filename, git, require
from prepare_component_version import prepare


def run(argv, cwd, env=None, capture=False, **kw):
    return subprocess.run(list(map(str, argv)), cwd=cwd, env=env, check=True,
                          stdout=subprocess.PIPE if capture else None, timeout=kw.pop("timeout", 1200), **kw)


@contextmanager
def tree(repo, path, commit):
    git(repo, "worktree", "add", "--quiet", "--detach", str(path), commit)
    try:
        require(commit_for(path, "HEAD") == commit and not git(path, "status", "--porcelain"),
                "build worktree not clean or at wrong commit")
        yield path
    finally:
        git(repo, "worktree", "remove", "--force", str(path))


def versions(src, cli, guis, version, env):
    want = re.findall(r"^const Protocol = ([0-9]+)$", (src / "internal/buildinfo/buildinfo.go").read_text(), re.M)
    require(len(want) == 1, "invalid source protocol declaration")
    for args in ([cli, "version", "--json"], *([gui, "__version"] for gui in guis)):
        result = json.loads(run(args, cli.parent, env, capture=True, timeout=30).stdout)
        data = result["data"]
        require(result.get("ok") is True and data.get("version") == version and data.get("protocol") == int(want[0]),
                f"binary version/protocol mismatch: {args[0]}")
        print(f"{Path(args[0]).name}: {data}", flush=True)


def windows(repo, tmp, commit, version, output):
    require(sys.platform == "win32" and platform.machine().lower() in ("amd64", "x86_64"), "requires native Windows x64")
    accepted = {}
    for i in (1, 2):
        env = dict(os.environ, GOCACHE=str(tmp / f"cache{i}"), GOTOOLCHAIN="local")
        # No shared Go build cache or injected .syso between the two compiles.
        with tree(repo, tmp / f"src{i}", commit) as src:
            prepare(src, version)
            run(["go", "generate", "./cmd/modavd-gui"], src, env)
            run(["pwsh", "-NoProfile", "-File", src / "build.ps1", "-Out", src / "out"], src, env)
            out = src / "out"
            archive = out / filename(version, "win-x64")
            run(["go", "run", "./internal/tools/mkzip", "-dir", out, "-version", version,
                 "-rev", commit, "-out", archive], src, env)
            check_zip(archive, "win-x64", version, commit)
            unpack = tmp / f"verify{i}"
            # All member names have passed the exact Windows whitelist before extraction.
            with zipfile.ZipFile(archive) as z:
                z.extractall(unpack)
            exes = (unpack / "tools/modavd.exe", unpack / "ModAVD.exe")
            versions(src, exes[0], exes[1:], version, env)
            for exe in exes:
                venv = dict(env, MANAGER_EXE=str(exe))
                info = run(["pwsh", "-NoProfile", "-Command",
                            "$v=(Get-Item -LiteralPath $env:MANAGER_EXE).VersionInfo;"
                            "@($v.FileVersion,$v.ProductVersion,"
                            "('{0}.{1}.{2}.{3}' -f $v.FileMajorPart,$v.FileMinorPart,$v.FileBuildPart,$v.FilePrivatePart),"
                            "('{0}.{1}.{2}.{3}' -f $v.ProductMajorPart,$v.ProductMinorPart,$v.ProductBuildPart,$v.ProductPrivatePart))"
                            "| ConvertTo-Json -Compress"], src, venv, capture=True)
                require(json.loads(info.stdout) == [version, version, version + ".0", version + ".0"],
                        f"wrong FileVersion/ProductVersion in {exe.name}")
            hashes = {p.relative_to(unpack).as_posix(): filehash(p) for p in exes}
            hashes[archive.name] = filehash(archive)
            print("native build", i, json.dumps(hashes, sort_keys=True), flush=True)
            if i == 1:
                accepted = hashes
            else:
                require(hashes == accepted, "non-reproducible CLI, GUI or ZIP")
                with output.open("xb") as f, archive.open("rb") as stream:
                    shutil.copyfileobj(stream, f)


def license_files(src, executables):
    files = {"LICENSES/Go-LICENSE.txt": Path(run(["go", "env", "GOROOT"], src, capture=True).stdout.decode().strip()) / "LICENSE"}
    modules = set()
    for exe in executables:
        for line in run(["go", "version", "-m", exe], src, capture=True).stdout.decode().splitlines():
            fields = line.split()
            if fields and fields[0] == "dep":
                modules.add(fields[1])
    for module in sorted(modules):
        folder = Path(json.loads(run(["go", "list", "-m", "-json", module], src, capture=True).stdout)["Dir"])
        docs = [p for p in folder.iterdir() if p.is_file() and re.fullmatch(r"(LICENSE|LICENCE|COPYING|NOTICE)(?:[.-].+)?", p.name, re.I)]
        require(docs, f"no third-party license in downloaded Go module {module}")
        for p in docs:
            name = "LICENSES/" + re.sub(r"[^A-Za-z0-9_.-]", "_", module + "-" + p.name) + ".txt"
            require(name not in files, f"license name collision: {name}")
            files[name] = p
    return files


def elf_amd64(path):
    with path.open("rb") as f:
        ident = f.read(20)
    return ident[:6] == b"\x7fELF\x02\x01" and ident[18:20] == b"\x3e\x00"


# The GTK build needs WebKitGTK even with --no-window. A full package that brings its own user interface takes the
# browser build, which starts everywhere, as its modavd-gui.
LINUX_PROGRAMS = ("modavd", "modavd-gui", "modavd-gui-browser")


def linux(repo, tmp, commit, version, output):
    require(sys.platform == "linux" and platform.machine() == "x86_64", "requires native Linux x64")
    with tree(repo, tmp / "src", commit) as src:
        prepare(src, version)
        out = src / "out/linux-x64"
        env = dict(os.environ, OUT_DIR=str(out), GOTOOLCHAIN="local", GOFLAGS="", GOWORK="off", GOENV="off")
        run(["pkg-config", "--exists", "gtk+-3.0", "webkit2gtk-4.1"], src, env)
        run(["./build.sh", "all"], src, env)
        run(["./build.sh", "browser"], src, env)
        run(["go", "test", "-tags", "gtk3", "./cmd/modavd-gui", "./internal/uiwindow"], src, dict(env, CGO_ENABLED="1"))
        exes = [out / name for name in LINUX_PROGRAMS]
        files = {p.name: p for p in exes}
        files.update({"LICENSE": src / "LICENSE", "NOTICE": src / "NOTICE", "README.txt": src / "scripts/linux-component-readme.txt"})
        files.update(license_files(src, exes))
        manifest = {"version": version, "platform": "linux-x64", "revision": commit, "files": {n: filehash(p) for n, p in files.items()}}
        (out / "modavd-manager.json").write_bytes((json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode())
        files["modavd-manager.json"] = out / "modavd-manager.json"
        archive = tmp / output.name
        with zipfile.ZipFile(archive, "x") as z:
            for n, p in sorted(files.items()):
                entry = zipfile.ZipInfo(n, (1980, 1, 1, 0, 0, 0))
                entry.create_system = 3
                entry.external_attr = (stat.S_IFREG | (0o755 if n in LINUX_PROGRAMS else 0o644)) << 16
                entry.compress_type = zipfile.ZIP_DEFLATED
                z.writestr(entry, p.read_bytes())
        check_zip(archive, "linux-x64", version, commit)
        unpack = tmp / "verify"
        unpack.mkdir()
        run(["unzip", "-qq", archive, "-d", unpack], src)
        relative = {p.relative_to(unpack).as_posix() for p in unpack.rglob("*") if p.is_file()}
        require(relative == set(files), "unexpected unpacked Linux payload")
        for n in relative:
            mode = (unpack / n).stat().st_mode
            require(stat.S_IMODE(mode) == (0o755 if n in LINUX_PROGRAMS else 0o644), f"incorrect mode: {n}")
            require(filehash(unpack / n) == filehash(files[n]), f"unpacked file mismatch: {n}")
        cli, gui, browser = (unpack / name for name in LINUX_PROGRAMS)
        require(all(elf_amd64(p) for p in (cli, gui, browser)), "entry point is not ELF64 x86-64")
        dyn = run(["ldd", gui], src, capture=True).stdout.decode()
        print(dyn, flush=True)
        require("not found" not in dyn and "libgtk-3.so" in dyn and "libwebkit2gtk-4.1.so" in dyn,
                "GTK/WebKitGTK dependencies not resolved")
        for p in (cli, browser):
            require("(NEEDED)" not in run(["readelf", "-d", p], src, capture=True).stdout.decode(), f"{p.name} is not standalone")
        versions(src, cli, (gui, browser), version, env)
        # Run the extracted GTK and browser modes under a virtual display; this does not start an instance.
        run(["dbus-run-session", "--", "xvfb-run", "-a", sys.executable, "-B",
             src / "scripts/linux_component_smoke.py", gui, tmp / "smoke"], src, env, timeout=120)
        with output.open("xb") as f, archive.open("rb") as stream:
            shutil.copyfileobj(stream, f)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("platform", choices=("win-x64", "linux-x64"))
    parser.add_argument("--version", required=True)
    parser.add_argument("--revision", required=True)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--work-dir", type=Path, help="existing parent for new temporary worktrees and caches")
    args = parser.parse_args()
    output = args.output.resolve()
    repo = Path.cwd()
    require(re.fullmatch(r"[a-f0-9]{40}", args.revision) and commit_for(repo, "HEAD") == args.revision, "wrong source commit")
    require(output.name == filename(args.version, args.platform) and not output.exists(), "wrong or occupied output")
    toolchain = re.findall(r"^toolchain (go\S+)$", (repo / "go.mod").read_text(), re.M)
    actual = run(["go", "env", "GOVERSION"], repo, dict(os.environ, GOTOOLCHAIN="local"), capture=True).stdout.decode().strip()
    require(toolchain == [actual], "installed Go does not match go.mod toolchain")
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="manager-", dir=args.work_dir) as d:
        (windows if args.platform == "win-x64" else linux)(repo, Path(d), args.revision, args.version, output)
    print(f"{filehash(output)}  {output.name}")


if __name__ == "__main__":
    main()
