"""Smoke the extracted GUI on an isolated Xvfb desktop; no KVM, emulator, or real user profile."""
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import time
from urllib.parse import unquote, urlsplit


def smoke(exe, work):
    work.mkdir()
    home, root = work / "home", work / "root"
    home.mkdir(mode=0o700)
    root.mkdir()
    marker = work / "opened"
    xdg = work / "xdg-open"
    # Record only the OS handoff to a private local file, not its contents or a login token.
    xdg.write_text('#!/bin/sh\nprintf "%s\\n" "$1" > "$COMPONENT_OPENED"\n')
    xdg.chmod(0o755)
    env = dict(os.environ, HOME=str(home), XDG_CACHE_HOME=str(home / "cache"), XDG_CONFIG_HOME=str(home / "config"),
               COMPONENT_OPENED=str(marker), PATH=str(work) + os.pathsep + os.environ["PATH"],
               GDK_BACKEND="x11", LIBGL_ALWAYS_SOFTWARE="1")
    env.pop("WAYLAND_DISPLAY", None)
    for browser in (False, True):
        proc = subprocess.Popen([str(exe), "--root", str(root), *(["--browser"] if browser else [])], cwd=work, env=env)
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
                    print("desktop: mapped ModAVD window; GTK 3 and WebKitGTK 4.1 loaded")
                    break
                time.sleep(0.25)
            else:
                raise RuntimeError("did not observe the selected manager mode")
        finally:
            if proc.poll() is None:
                proc.send_signal(signal.SIGTERM)
                proc.wait(timeout=12)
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
    smoke(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve())
