"""Smoke the extracted GUI on an isolated Xvfb desktop; no KVM, emulator, or real user profile."""
import argparse
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import time
from urllib.parse import unquote, urlsplit


def stop_session(proc):
    # GTK and WebKit helpers can outlive the parent and keep writing in HOME.
    # Signal only the process group created for this smoke run.
    try:
        os.killpg(proc.pid, signal.SIGTERM)
        deadline = time.monotonic() + 12
        while time.monotonic() < deadline:
            proc.poll()
            os.killpg(proc.pid, 0)
            time.sleep(0.05)
        os.killpg(proc.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    finally:
        proc.wait(timeout=3)


def smoke(exe, work, screenshot=None):
    work.mkdir()
    home, root = work / "home", work / "root"
    home.mkdir(mode=0o700)
    root.mkdir()
    marker = work / "opened"
    xdg = work / "xdg-open"
    # Record only the OS handoff to a private local file, not its contents or a login token.
    xdg.write_text('#!/bin/sh\nprintf "%s\\n" "$1" > "$COMPONENT_OPENED"\n')
    xdg.chmod(0o755)
    # Mesa may still write shader files as WebKit helpers exit. The disposable
    # Xvfb home is removed immediately after the smoke test.
    env = dict(os.environ, HOME=str(home), XDG_CACHE_HOME=str(home / "cache"), XDG_CONFIG_HOME=str(home / "config"),
               COMPONENT_OPENED=str(marker), PATH=str(work) + os.pathsep + os.environ["PATH"],
               GDK_BACKEND="x11", LIBGL_ALWAYS_SOFTWARE="1", MESA_SHADER_CACHE_DISABLE="true")
    env.pop("WAYLAND_DISPLAY", None)
    if screenshot is not None:
        # The photographed session has no personal browser/profile, credentials or network proxy.
        for key in list(env):
            if key.endswith("_TOKEN") or "SECRET" in key or "PROXY" in key.upper():
                env.pop(key)
        local_proxy = "http://127.0.0.1:1"
        env.update(XDG_DATA_HOME=str(home / "data"), XDG_STATE_HOME=str(home / "state"),
                   HTTP_PROXY=local_proxy, HTTPS_PROXY=local_proxy, ALL_PROXY=local_proxy,
                   NO_PROXY="localhost,127.0.0.1,::1", WEBKIT_DISABLE_DMABUF_RENDERER="1")
    # The third is the build without GTK, which a full package with its own user interface uses.
    plain = exe.with_name("modavd-gui-browser")
    for program, browser in ((exe, False), (exe, True), (plain, True)):
        marker.unlink(missing_ok=True)
        proc = subprocess.Popen([str(program), "--root", str(root), *(["--browser"] if browser else [])],
                                cwd=work, env=env, start_new_session=True)
        try:
            until = time.monotonic() + 35
            while time.monotonic() < until:
                if proc.poll() is not None:
                    raise RuntimeError(f"manager exited: {proc.returncode}")
                found = subprocess.run(["xdotool", "search", "--onlyvisible", "--name", "^ModAVD$"],
                                       capture_output=True, text=True)
                if browser and marker.exists() and marker.stat().st_size:
                    parsed = urlsplit(marker.read_text().strip())
                    handoff = Path(unquote(parsed.path)).resolve()
                    if (found.returncode == 0 or parsed.scheme != "file" or parsed.netloc or parsed.query
                            or not handoff.is_relative_to(home) or not handoff.is_file() or handoff.stat().st_mode & 0o077):
                        raise RuntimeError("incorrect browser mode or handoff")
                    if program == plain and "libgtk" in Path(f"/proc/{proc.pid}/maps").read_text():
                        raise RuntimeError("the browser build loaded GTK")
                    print(f"browser: {program.name} handed a local private document to xdg-open; no GTK window")
                    break
                if not browser and found.returncode == 0:
                    window = found.stdout.splitlines()[0]
                    pid = int(subprocess.check_output(["xdotool", "getwindowpid", window], text=True))
                    maps = Path(f"/proc/{pid}/maps").read_text()
                    if (Path(f"/proc/{pid}/exe").resolve() != exe or "libgtk-3.so" not in maps
                            or "libwebkit2gtk-4.1.so" not in maps or marker.exists()):
                        raise RuntimeError("visible window not backed by the packaged GTK/WebKitGTK manager")
                    if screenshot is not None:
                        parent = next(line.split()[1] for line in Path(f"/proc/{pid}/status").read_text().splitlines()
                                      if line.startswith("PPid:"))
                        if len(found.stdout.splitlines()) != 1 or int(parent) != proc.pid:
                            raise RuntimeError("Window is not the unique GTK child of this Manager")
                        sys.path.insert(0, str(Path(__file__).resolve().parent))
                        from linux_component_screenshot import capture
                        capture(window, screenshot)
                    print("desktop: mapped ModAVD window; GTK 3 and WebKitGTK 4.1 loaded")
                    break
                time.sleep(0.25)
            else:
                raise RuntimeError("did not observe the selected manager mode")
        finally:
            stop_session(proc)
    if screenshot is not None:
        # No package metadata/SDK in this synthetic root. Check the shipped CLI, without printing settings or paths.
        check_args = [str(exe.with_name("modavd")), "--root", str(root), "update"]
        state = json.loads(subprocess.check_output([*check_args, "status", "--json"], cwd=work, env=env, timeout=8))
        data = state["data"]
        checked = subprocess.run([*check_args, "check", "--json"], cwd=work, env=env, timeout=8, capture_output=True)
        error = json.loads(checked.stdout)
        if (state.get("ok") is not True or data.get("current_version") != "" or data.get("updatable") is not False
                or data.get("checked") is not False or not data.get("not_updatable_reason") or not checked.returncode
                or error.get("ok") is not False or error.get("error", {}).get("code") != "not_ready"):
            raise RuntimeError("No-SDK package/update status does not match the shipped Linux Manager")
        print("CLI: no package version; a root that is no full package is not compared with a release", flush=True)
    # Execute as nobody inside a new empty filesystem with no loader, GTK, WebKitGTK, SDK or emulator.
    empty = work / "cli-only"
    empty.mkdir(mode=0o755)
    for program, *version in ((exe.with_name("modavd"), "version", "--json"), (plain, "__version")):
        shutil.copy2(program, empty / program.name)
        args = ["sudo", "-n", "chroot", "--userspec=65534:65534", str(empty), "/" + program.name, *version]
        actual = json.loads(subprocess.check_output(args, timeout=15))
        native = json.loads(subprocess.check_output([program, *version], timeout=15))
        if actual != native or native.get("ok") is not True:
            raise RuntimeError(f"{program.name} without runtime libraries differs")
        print(f"{program.name}: version JSON unchanged in empty chroot with no GTK or SDK")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("gui", type=Path)
    parser.add_argument("work", type=Path)
    parser.add_argument("--screenshot", type=Path, help="PR-only fresh window PNG, not a release asset")
    args = parser.parse_args()
    smoke(args.gui.resolve(), args.work.resolve(), args.screenshot)
