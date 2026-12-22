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



def group_has_running_members(pgid):
    # Adopted grandchildren may remain as zombies until init reaps them; they
    # can no longer touch the smoke profile. stat's comm can contain spaces or ')'.
    for entry in Path("/proc").iterdir():
        if not entry.name.isdecimal():
            continue
        try:
            state, _, group, session, *_ = (entry / "stat").read_text(errors="replace").rsplit(")", 1)[1].split()
        except (FileNotFoundError, ProcessLookupError, PermissionError):
            continue
        if group == session == str(pgid) and state not in ("Z", "X"):
            return True
    return False


def wait_for_group(pgid, timeout):
    deadline = time.monotonic() + timeout
    while group_has_running_members(pgid):
        if time.monotonic() >= deadline:
            return False
        time.sleep(0.05)
    return True


def stop_manager(proc):
    # Let the Manager close its window and WebKit connections normally first.
    try:
        if proc.poll() is None:
            proc.terminate()
            proc.wait(timeout=12)
    finally:
        # The direct Manager may already have exited while the GTK window,
        # WebKit helpers, or xdg-open are still using the isolated profile.
        # Popen created this session, so neither Xvfb nor DBus belongs to it.
        if group_has_running_members(proc.pid):
            for sig in (signal.SIGTERM, signal.SIGKILL):
                try:
                    os.killpg(proc.pid, sig)
                except ProcessLookupError:
                    break
                if wait_for_group(proc.pid, 2):
                    break
            else:
                raise RuntimeError("manager smoke process group did not stop")
        proc.wait(timeout=2)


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
    for browser in (False, True):
        proc = subprocess.Popen([str(exe), "--root", str(root), *(["--browser"] if browser else [])],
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
                    print("browser: local private document handed to xdg-open; no GTK window")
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
            smoke_error = sys.exception()
            try:
                stop_manager(proc)
            except Exception as cleanup_error:
                if smoke_error is None:
                    raise
                smoke_error.add_note(f"manager teardown also failed: {cleanup_error}")
    if screenshot is not None:
        # No package metadata/SDK in this synthetic root. Check the shipped CLI, without printing settings or paths.
        check_args = [str(exe.with_name("modavd")), "--root", str(root), "update"]
        state = json.loads(subprocess.check_output([*check_args, "status", "--json"], cwd=work, env=env, timeout=8))
        data = state["data"]
        checked = subprocess.run([*check_args, "check", "--json"], cwd=work, env=env, timeout=8, capture_output=True)
        error = json.loads(checked.stdout)
        if (state.get("ok") is not True or data.get("current_version") != "" or data.get("updatable") is not False
                or data.get("checked") is not False or not data.get("not_updatable_reason") or not checked.returncode
                or error.get("ok") is not False or error.get("error", {}).get("code") != "unsupported"):
            raise RuntimeError("No-SDK package/update status does not match the shipped Linux Manager")
        print("CLI: no package version; distribution update unsupported on the disposable Linux root", flush=True)
    # Execute as nobody inside a new empty filesystem with no loader, GTK, WebKitGTK, SDK or emulator.
    empty = work / "cli-only"
    empty.mkdir(mode=0o755)
    shutil.copy2(exe.with_name("modavd"), empty / "modavd")
    args = ["sudo", "-n", "chroot", "--userspec=65534:65534", str(empty), "/modavd", "version", "--json"]
    actual = json.loads(subprocess.check_output(args, timeout=15))
    native = json.loads(subprocess.check_output([exe.with_name("modavd"), "version", "--json"], timeout=15))
    if actual != native or native.get("ok") is not True:
        raise RuntimeError("CLI without runtime libraries differs")
    print("CLI: version JSON unchanged in empty chroot with no GTK or SDK")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("gui", type=Path)
    parser.add_argument("work", type=Path)
    parser.add_argument("--screenshot", type=Path, help="PR-only fresh window PNG, not a release asset")
    args = parser.parse_args()
    smoke(args.gui.resolve(), args.work.resolve(), args.screenshot)
