"""Manual, reversible QA8 diagnostic; never imported by the manager or Flutter UI."""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import re
import statistics
import subprocess
import threading
import time
from typing import Callable

FRIDA_VERSION = "17.32.1"
SELECT = ["-H", "127.0.0.1", "-P", "20050", "-s", "emulator-20080"]
PKG = "com.bilibili.azurlane"
EXPECTED = "0530e2188fba8402fd912333245e7f6507d413c47e1ea5df06e2161ad33a7e5e"
SECURITY = re.compile(r"anogs|tersafe|anticheat|anti.cheat|tss_sdk", re.I)
AGREEMENT = re.compile(r"(?:topResumedActivity|mResumedActivity).*" + re.escape(PKG) + r"/[^\s}]*\bAgreementWebActivity(?=[\s}]|$)")
APP_EVENTS = ("eglSwapBuffers", "QueuePresentKHR", "acquireBuffer")
SF_EVENTS = ("presentDisplay display:0", "HwcPresentDisplay")
ADB = Callable[..., str]


def require(condition: bool, message: str) -> None:
    if not condition:
        raise RuntimeError(message)


def config(path: Path) -> dict[str, str]:
    return dict(line.split("=", 1) for line in path.read_text(encoding="utf-8-sig").splitlines() if "=" in line)


def verify_root(root: Path) -> Path:
    """Require the explicitly identified disposable QA root/instance, not an arbitrary serial."""
    root = root.resolve(strict=True)
    avd = root / "avd" / "mas_8.avd"
    ini = config(root / "avd" / "mas_8.ini")
    require(Path(ini.get("path", "")).resolve() == avd.resolve(strict=True), "Unexpected QA8 AVD path")
    require(ini.get("target") == "android-37.0", "Unexpected QA8 target")
    cfg = config(avd / "config.ini")
    require(cfg.get("avd.ini.displayname") == "HighFPS-QA", "Not the designated disposable HighFPS-QA instance")
    require(cfg.get("hw.lcd.vsync") == "240", "QA8 target must be 240Hz")
    metadata = json.loads((root / "mas-avd.json").read_text(encoding="utf-8-sig"))["instances"]["8"]
    require(metadata.get("engine") == "next" and metadata.get("initialized") is True, "QA8 must be initialized Next")
    adb = root / "sdk" / "platform-tools" / "adb.exe"
    require(adb.is_file(), "Expected SDK adb.exe missing")
    return adb


def make_adb(executable: Path) -> ADB:
    def adb(*args: str) -> str:
        return subprocess.run([str(executable), *SELECT, *args], check=True, capture_output=True,
                              text=True, encoding="utf-8", errors="replace", timeout=30).stdout.strip()
    return adb


def validate(adb: ADB, port: int, expected_pid: str | None = None) -> str:
    name = adb("emu", "avd", "name").splitlines()
    require(bool(name) and name[0] == "mas_8", "Not QA8")
    require(adb("shell", "getprop", "ro.build.version.sdk") == "37", "Unexpected guest API")
    require(adb("shell", "getenforce") == "Enforcing", "SELinux not enforcing")
    require(adb("shell", "su", "0", "id").startswith("uid=0("), "Existing authorized QA root required")
    path = adb("shell", "pm", "path", PKG)
    require(path.startswith("package:") and "\n" not in path, "Unexpected package path")
    digest = adb("shell", "sha256sum", path[8:]).split()
    require(bool(digest) and digest[0].lower() == EXPECTED, "APK hash differs")
    pid = adb("shell", "pidof", PKG)
    require(pid.isdecimal() and (expected_pid is None or pid == expected_pid), "Unexpected process")
    activity = adb("shell", "dumpsys", "activity", "activities")
    require(AGREEMENT.search(activity) is not None, "Only pre-agreement activity approved")
    mappings = adb("shell", "su", "0", "cat", "/proc/" + pid + "/maps")
    require("libunity.so" in mappings and "libil2cpp.so" in mappings, "Missing Unity mappings")
    require(SECURITY.search(mappings) is None, "Security module loaded; stop")
    entries = [line.split() for line in adb("forward", "--list").splitlines()]
    match = [entry for entry in entries if len(entry) == 3 and entry[1] == f"tcp:{port}"]
    require(match == [["emulator-20080", f"tcp:{port}", "tcp:27042"]], "Port is not exclusive QA8 forwarding")
    return pid


def parse_rates(trace: str, pid: str) -> dict:
    events: dict[str, list[float]] = {}
    for line in trace.splitlines():
        m = re.search(r"\s(\d+\.\d+): tracing_mark_write: B\|(\d+)\|(.+)$", line)
        if not m:
            continue
        ts, owner, name = m.groups()
        if owner == pid and name in APP_EVENTS:
            events.setdefault(name, []).append(float(ts))
        elif name in SF_EVENTS:
            events.setdefault("SF:" + name, []).append(float(ts))
    rates = {}
    for name, ts in events.items():
        ts.sort()
        dl = [(b-a)*1000 for a, b in zip(ts, ts[1:])]
        rates[name] = {"count": len(ts), "fps": round((len(ts)-1)/(ts[-1]-ts[0]), 2)
                       if len(ts)>1 and ts[-1]>ts[0] else None,
                       "p50_ms": round(statistics.median(dl), 3) if dl else None}
    require(any(rates.get(event, {}).get("fps") for event in APP_EVENTS[:2]), "No real application present events")
    return rates


def capture(adb: ADB, out_dir: Path, label: str, pid: str, port: int) -> dict:
    validate(adb, port, pid)
    mode = adb("shell", "dumpsys", "display")
    active = re.findall(r"mActiveRenderFrameRate=([0-9.]+)", mode)
    require(any(abs(float(x)-240)<.1 for x in active), "Display not active 240Hz")
    trace = adb("shell", "atrace", "-b", "32768", "-t", "4", "-a", PKG, "gfx")
    validate(adb, port, pid)
    result = {"phase": label, "pid": pid, "active_render_hz": active, "rates": parse_rates(trace, pid)}
    with (out_dir / (label + ".trace")).open("x", encoding="utf-8") as f:
        f.write(trace)
    print(json.dumps(result), flush=True)
    return result


def run(adb: ADB, out_dir: Path, port: int) -> None:
    import frida  # Official pinned dependency, not bundled or imported by standalone tests.
    require(frida.__version__ == FRIDA_VERSION, "Unverified Frida version")

    def bounded(fn, *args, seconds=20):
        token = frida.Cancellable()
        timer = threading.Timer(seconds, token.cancel)
        timer.daemon = True
        timer.start()
        try:
            with token:
                return fn(*args)
        finally:
            timer.cancel()

    pid = validate(adb, port)
    prefix = time.strftime("game-fps-%Y%m%d-%H%M%S")
    before = capture(adb, out_dir, prefix + "-before", pid, port)
    device = bounded(frida.get_device_manager().add_remote_device, "127.0.0.1:" + str(port))
    entries = bounded(device.enumerate_processes)
    matches = [x for x in entries if x.pid == int(pid)]
    applications = bounded(device.enumerate_applications)
    identities = [x for x in applications if x.pid == int(pid) and x.identifier == PKG]
    require(len(matches) == len(identities) == 1 and matches[0].name == identities[0].name, "Process identity mismatch")
    validate(adb, port, pid)
    session = bounded(device.attach, int(pid))
    script = None
    restore_needed = False
    original = None
    try:
        script = bounded(session.create_script, Path(__file__).with_name("adapter.js").read_text(encoding="utf-8-sig"))
        script.on("message", lambda message, data: print("frida-message", message, flush=True))
        bounded(script.load)
        original = bounded(script.exports_sync.readtarget)
        print("Initial native Unity target:", original, flush=True)
        require(type(original) is int and -1 <= original <= 500, "Invalid native target")
        validate(adb, port, pid)
        restore_needed = True
        changed = bounded(script.exports_sync.test240)
        print("Native Unity target changed:", changed, flush=True)
        require(changed.get("before") == original and changed.get("after") == 240, "Unity setter not verified")
        time.sleep(2)
        after = capture(adb, out_dir, prefix + "-after", pid, port)
        validate(adb, port, pid)
        result = bounded(script.exports_sync.restore)
        require(result == original, "Restoration mismatch")
        restore_needed = False
        time.sleep(2)
        restored = capture(adb, out_dir, prefix + "-restored", pid, port)
        with (out_dir / (prefix + ".json")).open("x", encoding="utf-8") as f:
            json.dump({"original_target": original, "before": before, "after": after, "restored": restored}, f, indent=2)
    finally:
        if restore_needed and script is not None:
            try:
                validate(adb, port, pid)
                result = bounded(script.exports_sync.restore)
                require(result == original, "Restoration mismatch")
                print("Rollback verified:", result, flush=True)
            except Exception as err:
                print("Rollback not verified; QA operator must stop this game process:", err, flush=True)
        if script is not None:
            try:
                bounded(script.unload)
            except Exception as err:
                print("Unload issue:", err, flush=True)
        try:
            bounded(session.detach)
        except Exception as err:
            print("Detach issue:", err, flush=True)


def verify_out_dir(path: Path, repo_root: Path | None = None) -> Path:
    """Raw trace data must never be written into the source checkout."""
    out = path.resolve(strict=True)
    root = (repo_root if repo_root is not None else Path(__file__).resolve().parents[3]).resolve(strict=True)
    require(out.is_dir(), "Output directory must already exist")
    require(not out.is_relative_to(root), "Output directory must be outside repository")
    return out


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--qa8-approved", action="store_true", required=True)
    parser.add_argument("--qa-root", type=Path, required=True)
    parser.add_argument("--out-dir", type=Path, required=True)
    parser.add_argument("--forwarded-port", type=int, required=True)
    args = parser.parse_args()
    require(1024 <= args.forwarded_port <= 65535, "Invalid loopback port")
    out_dir = verify_out_dir(args.out_dir)
    run(make_adb(verify_root(args.qa_root)), out_dir, args.forwarded_port)


if __name__ == "__main__":
    main()
