"""Smoke the extracted Linux programs with a private home: no real display, KVM, emulator or user profile."""
import argparse
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import time
from urllib.parse import unquote, urlsplit
from urllib.request import ProxyHandler, build_opener


def stop_session(proc):
    # Signal only the process group created for this smoke run.
    try:
        os.killpg(proc.pid, signal.SIGTERM)
        proc.wait(timeout=12)
    except (ProcessLookupError, subprocess.TimeoutExpired):
        pass
    finally:
        if proc.poll() is None:
            os.killpg(proc.pid, signal.SIGKILL)
        proc.wait(timeout=3)


def smoke(gui, work):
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
               COMPONENT_OPENED=str(marker), PATH=str(work) + os.pathsep + os.environ["PATH"])
    env.pop("WAYLAND_DISPLAY", None)
    env.pop("DISPLAY", None)
    opener = build_opener(ProxyHandler({}))
    # The manager only looks whether there is a display. Nothing connects to this one.
    for display, args in ((None, []), (":987", []), (":987", ["--browser"]), (":987", ["--no-window"])):
        marker.unlink(missing_ok=True)
        opens = display is not None and "--no-window" not in args
        proc = subprocess.Popen([str(gui), "--root", str(root), *args], cwd=work,
                                env=env | ({"DISPLAY": display} if display else {}), start_new_session=True)
        try:
            until = time.monotonic() + 35
            while True:
                if proc.poll() is not None:
                    raise RuntimeError(f"manager exited: {proc.returncode}")
                states = list((home / "cache/ModAVD").glob("ui-*.json"))
                if states and (not opens or marker.exists() and marker.stat().st_size):
                    break
                if time.monotonic() > until:
                    raise RuntimeError("the manager did not start or did not open the browser")
                time.sleep(0.25)
            port = json.loads(states[0].read_text())["port"]
            with opener.open(f"http://127.0.0.1:{port}/", timeout=10) as page:
                if page.status != 200 or b"<html" not in page.read():
                    raise RuntimeError("the manager does not serve its page")
            if opens:
                parsed = urlsplit(marker.read_text().strip())
                handoff = Path(unquote(parsed.path)).resolve()
                if (parsed.scheme != "file" or parsed.netloc or parsed.query or not handoff.is_relative_to(home)
                        or not handoff.is_file() or handoff.stat().st_mode & 0o077):
                    raise RuntimeError("incorrect browser handoff")
            else:
                time.sleep(1)
                if marker.exists():
                    raise RuntimeError("the browser was opened")
            print(f"manager: display {display}, {args}: page served, browser {'opened' if opens else 'not opened'}", flush=True)
        finally:
            stop_session(proc)
    # No package metadata or SDK in this synthetic root. Settings and paths are not printed.
    cli = gui.with_name("modavd")
    check_args = [str(cli), "--root", str(root), "update"]
    state = json.loads(subprocess.check_output([*check_args, "status", "--json"], cwd=work, env=env, timeout=8))
    data = state["data"]
    checked = subprocess.run([*check_args, "check", "--json"], cwd=work, env=env, timeout=8, capture_output=True)
    error = json.loads(checked.stdout)
    if (state.get("ok") is not True or data.get("current_version") != "" or data.get("updatable") is not False
            or data.get("checked") is not False or not data.get("not_updatable_reason") or not checked.returncode
            or error.get("ok") is not False or error.get("error", {}).get("code") != "not_ready"):
        raise RuntimeError("No-SDK package/update status does not match the shipped Linux Manager")
    print("CLI: no package version; a root that is no full package is not compared with a release", flush=True)
    # Execute as nobody inside a new empty filesystem with no loader, libraries, SDK or emulator.
    empty = work / "empty-root"
    empty.mkdir(mode=0o755)
    for program, *version in ((cli, "version", "--json"), (gui, "__version")):
        shutil.copy2(program, empty / program.name)
        args = ["sudo", "-n", "chroot", "--userspec=65534:65534", str(empty), "/" + program.name, *version]
        actual = json.loads(subprocess.check_output(args, timeout=15))
        native = json.loads(subprocess.check_output([program, *version], timeout=15))
        if actual != native or native.get("ok") is not True:
            raise RuntimeError(f"{program.name} without runtime libraries differs")
        print(f"{program.name}: version JSON unchanged in an empty chroot", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("gui", type=Path)
    parser.add_argument("work", type=Path)
    args = parser.parse_args()
    smoke(args.gui.resolve(), args.work.resolve())
