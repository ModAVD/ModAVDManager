"""Capture only a real PR-signed Mac Manager window or the same live app's browser page."""

import argparse
import base64
import ctypes
import hashlib
import http.cookiejar
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from urllib import error, request

sys.path.insert(0, str(Path(__file__).resolve().parent))
from macos_component_reuse import CORE_BUILD, PACKAGE_VERSIONS, load_assembler

CHROME = Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
PACKAGE = PACKAGE_VERSIONS[-1]


class Blocked(RuntimeError):
    """Known runner/UI capture limitations, safe to include in public PR evidence."""


def state_file(home):
    return home / "Library/Application Support/ModAVD"


def clean_env(home, tmp):
    return {"HOME": str(home), "TMPDIR": str(tmp), "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
            "MODAVD_LANG": "zh-CN"}


def executable_of(pid):
    if type(pid) is not int or pid <= 1:
        return None
    lib = ctypes.CDLL("/usr/lib/libproc.dylib")
    probe = lib.proc_pidpath
    probe.argtypes = (ctypes.c_int, ctypes.c_void_p, ctypes.c_uint32)
    probe.restype = ctypes.c_int
    path = ctypes.create_string_buffer(4096)
    return Path(os.fsdecode(path.value)).resolve() if probe(pid, path, len(path)) > 0 else None


def proc_args(pid):
    return subprocess.run(["/bin/ps", "-ww", "-p", str(pid), "-o", "command="], timeout=3,
                          capture_output=True, text=True, check=False).stdout


def stop(pid, which, marker):
    if pid and pid > 1 and executable_of(pid) == which.resolve() and str(marker) in proc_args(pid):
        try:
            os.kill(pid, signal.SIGTERM)
        except ProcessLookupError:
            pass


def start(app, root, home, tmp, mode):
    # LaunchServices did not preserve the expected private process/state association on hosted macOS.
    # A direct exec of the exact signed bundle entry guarantees HOME and retains our child handle.
    return subprocess.Popen([app, "--root", root, mode], cwd=root, env=clean_env(home, tmp),
                            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def close_app(process):
    if process is not None and process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            process.kill()  # only this disposable PR process, with no loaded emulator or user data
            process.wait(timeout=3)


def helper(executable, *args, timeout=5):
    out = subprocess.run([executable, *args], timeout=timeout, capture_output=True, check=True)
    return json.loads(out.stdout)


def wait_state(process, app, home, root, proof):
    # Same identifier as host.ManagerRootKey on Unix: restrict all reads to one private state file.
    st = root.stat()
    slot = hashlib.sha256(f"{st.st_dev}:{st.st_ino}".encode("ascii")).hexdigest()[:16]
    path = state_file(home) / ("ui-" + slot + ".json")
    until = time.monotonic() + 12
    proof.update(privateStateFound=False, privateStatePidMatches=False, privateStateRootMatches=False,
                 privateStateLoopbackMatches=False, privateStateTokenShapeMatches=False, signedProcessObserved=False)
    while time.monotonic() < until:
        if process.poll() is not None:
            proof["managerExit"] = process.returncode
            break
        actual = executable_of(process.pid)
        if actual is not None:
            proof["signedProcessObserved"] = actual == app
            if actual != app:
                raise Blocked("Manager child is not the selected signed bundle executable")
        if path.is_file() and not path.is_symlink():
            proof["privateStateFound"] = True
            try:
                candidate = json.loads(path.read_bytes())
            except (OSError, ValueError):
                time.sleep(0.20)
                continue
            proof["privateStatePidMatches"] = candidate.get("pid") == process.pid
            proof["privateStateRootMatches"] = Path(candidate.get("root", "/")).resolve() == root
            url, token = candidate.get("url", ""), candidate.get("token", "")
            match = re.fullmatch(r"http://127\.0\.0\.1:([1-9][0-9]{0,4})/", url)
            proof["privateStateLoopbackMatches"] = bool(match and 0 < int(match[1]) <= 65535
                                                       and int(match[1]) == candidate.get("port"))
            proof["privateStateTokenShapeMatches"] = bool(re.fullmatch(r"[a-f0-9]{64}", token))
            if all(proof[k] for k in ("privateStatePidMatches", "privateStateRootMatches", "privateStateLoopbackMatches",
                                        "privateStateTokenShapeMatches", "signedProcessObserved")):
                return url, token
        time.sleep(0.20)
    # Only summarize recognized features of the fixture's app log; raw logs include paths and are never exported.
    log = root / "logs/modavd-ui.log"
    if log.is_file() and not log.is_symlink():
        observed = log.read_text(encoding="utf-8", errors="replace")[-4000:]
        proof["fixtureLog"] = {"serverLogged": "管理器已启动:" in observed,
                               "stateWriteErrorLogged": "写不了管理器状态文件" in observed,
                               "appWindowLogged": "应用窗口打开管理器" in observed,
                               "windowOpenErrorLogged": "打不开管理器窗口" in observed}
    raise Blocked("Could not bind the signed Manager child to its private loopback state")


def http_json(opener, base, path, body=None, method=None, timeout=5):
    data = json.dumps(body).encode() if body is not None else None
    msg = request.Request(base + path, data=data, method=method, headers={"Content-Type": "application/json"})
    with opener.open(msg, timeout=timeout) as response:
        raw = response.read(16 << 20)
        return json.loads(raw)


def verify_live_app(url, token, unpacked, receipt):
    opener = request.build_opener(request.ProxyHandler({}), request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
    try:
        # This token exists only in the temporary runner HOME and is never logged or exported.
        with opener.open(url + "?t=" + token, timeout=5) as response:
            if response.geturl() != url or b"<title>ModAVD</title>" not in response.read(512 << 10):
                raise Blocked("The live signed Manager did not return its own page")
        info = http_json(opener, url, "api/info")
        items = http_json(opener, url, "api/instances")
    except (OSError, ValueError):
        raise Blocked("The live Manager login/API did not respond on loopback") from None
    root = info.get("root") or {}
    if (info.get("version") != receipt["managerVersion"] or info.get("protocol") != receipt["protocol"]
            or root.get("version") != PACKAGE or root.get("build_id") != CORE_BUILD
            or Path(root.get("root", "/")).resolve() != unpacked or "instances" not in items
            or items["instances"] not in ([], None)):
        raise Blocked("Live Manager returned an unexpected M, B, core build, root or instance list")


def child_chrome(manager, profile, url):
    ps = subprocess.run(["/bin/ps", "-axww", "-o", "pid=,ppid=,command="],
                        timeout=5, capture_output=True, text=True, check=True)
    for line in ps.stdout.splitlines():
        fields = line.strip().split(None, 2)
        if len(fields) != 3 or fields[1] != str(manager):
            continue
        pid, command = int(fields[0]), fields[2]
        if (f"--user-data-dir={profile}" in command and f"--app={url}" in command
                and executable_of(pid) == CHROME.resolve()):
            return pid
    return None


def window_png(tool, manager, profile, url, path, info):
    until = time.monotonic() + 9
    while time.monotonic() < until:
        chrome = child_chrome(manager, profile, url)
        if not chrome:
            time.sleep(0.25)
            continue
        reply = helper(tool, "windows", str(chrome))
        info.update(chromePid=chrome, windowListAvailable=reply["windowListAvailable"],
                    screenCaptureAuthorized=reply["screenCaptureAuthorized"])
        windows = reply["owned"]
        titled = [w for w in windows if w["managerTitle"]]
        info["ownedStandardWindows"] = len(windows)
        if len(titled) != 1:
            time.sleep(0.25)
            continue
        # The exact standard-layer window is owned by our Chrome process and titled by the live page.
        # No full desktop, interactive selection, other applications, or pre-existing user profile.
        identifier = titled[0]["id"]
        time.sleep(0.75)  # allow the page to paint after Chrome updates the title
        again = helper(tool, "windows", str(chrome))
        if not any(w["id"] == identifier and w["managerTitle"] for w in again["owned"]):
            continue
        capture = subprocess.run(["/usr/sbin/screencapture", "-x", "-o", "-t", "png", "-l", str(identifier), path],
                                 timeout=8, capture_output=True, check=False)
        info.update(windowId=identifier, screencaptureExit=capture.returncode)
        if capture.returncode or not path.is_file():
            raise Blocked("Window-ID grab did not produce an image; see runner screen-permission flag and exit code")
        pixels = helper(tool, "inspect", path)
        if not pixels["nonblank"]:
            raise Blocked("Window-ID grab returned an empty or uniform image")
        return pixels
    raise Blocked("Runner exposed no uniquely titled on-screen Manager Chrome window within nine seconds")


def webdriver_fallback(tool, chrome_driver, url, token, home, tmp, work, path):
    env = clean_env(home, tmp)
    driver_log = work / "driver.log"
    pending = None
    opener = request.build_opener(request.ProxyHandler({}))
    with driver_log.open("wb") as silent:
        driver = subprocess.Popen([chrome_driver, "--port=0"], env=env, stdin=subprocess.DEVNULL,
                                  stdout=silent, stderr=subprocess.STDOUT)
        try:
            deadline = time.monotonic() + 6
            while time.monotonic() < deadline and driver.poll() is None:
                match = re.search(rb"started successfully on port ([0-9]+)", driver_log.read_bytes(), re.I)
                if match and 0 < int(match[1]) <= 65535:
                    break
                time.sleep(0.20)
            else:
                raise Blocked("Runner's ChromeDriver did not provide a private loopback endpoint")
            endpoint = "http://127.0.0.1:" + match[1].decode("ascii") + "/"
            profile = home / "headless-browser"
            payload = {"capabilities": {"alwaysMatch": {"browserName": "chrome",
                         "goog:chromeOptions": {"binary": str(CHROME), "args": [
                             "--headless=new", "--window-size=1180,760", "--no-first-run",
                             "--disable-background-networking", "--disable-component-update",
                             "--disable-sync", "--disable-extensions", "--disable-breakpad",
                             "--no-proxy-server", "--user-data-dir=" + str(profile),
                         ]}}}}
            result = http_json(opener, endpoint, "session", payload, timeout=12)["value"]
            sid = result["sessionId"]
            if not re.fullmatch(r"[a-f0-9]{32}", sid):
                raise Blocked("ChromeDriver did not return a local session ID")
            pending = "session/" + sid
            http_json(opener, endpoint, pending + "/url", {"url": url + "?t=" + token}, timeout=10)
            def cdp(method, params=None):
                return http_json(opener, endpoint, pending + "/goog/cdp/execute",
                                 {"cmd": method, "params": params or {}})["value"]
            expression = """(() => {
                const b = document.querySelector('.brand-name'), v = document.querySelector('#ver');
                const shown = x => !!x && !x.hidden && x.getBoundingClientRect().width > 0
                                   && x.getBoundingClientRect().height > 0;
                return { page: location.origin + location.pathname, query: location.search,
                    title: document.title, brand: shown(b) ? b.textContent.trim() : '',
                    version: shown(v) ? v.textContent.trim() : '' };
            })()"""
            deadline = time.monotonic() + 10
            while time.monotonic() < deadline:
                page = cdp("Runtime.evaluate", {"expression": expression, "returnByValue": True})["result"].get("value")
                if page == {"page": url, "query": "", "title": "ModAVD", "brand": "ModAVD", "version": PACKAGE}:
                    break
                time.sleep(0.2)
            else:
                raise Blocked("The real browser page did not render the expected Manager header and B")
            raw = cdp("Page.captureScreenshot", {"format": "png", "fromSurface": True})["data"]
            path.write_bytes(base64.b64decode(raw, validate=True))
            pixels = helper(tool, "inspect", path)
            if not pixels["nonblank"]:
                raise Blocked("Chrome DevTools returned an empty or uniform viewport")
            return pixels
        except (OSError, ValueError, KeyError) as exc:
            detail = f"HTTP {exc.code}" if isinstance(exc, error.HTTPError) else type(exc).__name__
            # WebDriver exceptions can contain the login URL. Export the error class/code only.
            raise Blocked("Chrome page capture could not complete (" + detail + ")") from None
        finally:
            if pending is not None:
                try:
                    http_json(opener, endpoint, pending, method="DELETE", timeout=3)
                except (OSError, ValueError):
                    pass
            if driver.poll() is None:
                driver.terminate()
                try:
                    driver.wait(timeout=4)
                except subprocess.TimeoutExpired:
                    driver.kill()
                    driver.wait(timeout=2)


def capture(args, output, work, evidence):
    assembler = load_assembler(args.builder)
    builder = assembler.manager_module()
    codec = assembler.mgr_component
    pin = builder.manager_builder_pin(args.manager_source, args.revision)
    if builder.checked_builder() != pin or args.archive.is_symlink() or args.archive.name != codec.asset_name(args.tag):
        raise Blocked("Expected the Manager PR's exact builder checkout and accepted native ZIP")
    builder.checked_tag(args.manager_source, args.tag, args.revision)
    state = builder.source_state(args.manager_source, args.revision)
    unpacked = work / "layout"
    codec.unpack(args.archive, unpacked)
    receipt = codec.verify(unpacked, args.tag, state, builder, expected_builder=pin, probe=True)
    evidence.update(zipSha256=codec.sha(args.archive), managerRevision=receipt["revision"],
                    builderCommit=pin, managerVersion=receipt["managerVersion"], protocol=receipt["protocol"],
                    fixturePackageVersion=PACKAGE, fixtureCoreBuild=CORE_BUILD,
                    scope="Real Manager on an isolated synthetic root; no SDK, instance, or public release")
    source_properties = unpacked / "sdk/emulator/source.properties"
    source_properties.parent.mkdir(parents=True)
    source_properties.write_text(f"Pkg.BuildId={CORE_BUILD}\nPkg.Revision=37.2.10\n", encoding="ascii")
    assembler.write_json(unpacked / "modavd-manifest.json", {"schema": 1, "version": PACKAGE, "build": CORE_BUILD,
                                                            "platform": "macos-arm64"})
    tool = work / "window-helper"
    native = Path(__file__).with_name("macos_component_screen.swift")
    clang = subprocess.run(["/usr/bin/xcrun", "swiftc", "-swift-version", "5", native, "-o", tool],
                           capture_output=True, text=True, timeout=55, check=False)
    if clang.returncode:
        # This source is checked into the repo and does not contain login/runtime data.
        print(clang.stderr[-4000:], file=sys.stderr)
        raise Blocked("Runner could not compile the reviewed macOS window helper")
    app = (unpacked / codec.ENTRY).resolve()
    home, tmp = work / "home", work / "temp"
    for directory in (home, tmp):
        directory.mkdir(mode=0o700)
    if not CHROME.is_file() or not os.access(CHROME, os.X_OK):
        raise Blocked("The hosted runner did not have Google Chrome at the product's expected path")
    process = None
    info = {}
    evidence["windowAttempt"] = info
    try:
        try:
            process = start(app, unpacked, home, tmp, "--chrome-window")
            info.update(managerPid=process.pid, launch="signed bundle executable")
            url, token = wait_state(process, app, home, unpacked, info)
            verify_live_app(url, token, unpacked, receipt)
            info["liveManagerVerified"] = True
            seen = work / "owned-window.png"
            pixels = window_png(tool, process.pid, state_file(home) / "ui-chrome", url, seen, info)
            return publish_image(assembler, seen, output / "macos-manager-window.png", pixels, "window-id")
        except (Blocked, subprocess.SubprocessError) as exc:
            info["reason"] = str(exc) if isinstance(exc, Blocked) else "Native window helper failed (" + type(exc).__name__ + ")"
        # Screen Recording/WindowServer failure does not justify a full-desktop capture. If necessary restart the
        # exact signed app with no window, then use a native Chrome process to render only its live localhost page.
        driver = shutil.which("chromedriver")
        if not driver and (driver_dir := os.environ.get("CHROMEWEBDRIVER")):
            candidate = Path(driver_dir) / "chromedriver"
            driver = str(candidate) if candidate.is_file() else None
        if not driver:
            raise Blocked("Window capture unavailable and runner did not provide ChromeDriver for the live page")
        # Always open the same bundle without any desktop side effect for the CDP fallback. Closing a failed app
        # mode browser can also stop its server, so never race that server's exit with ChromeDriver.
        stop(info.get("chromePid"), CHROME, state_file(home) / "ui-chrome")
        close_app(process)
        process = start(app, unpacked, home, tmp, "--no-window")
        fallback = {"managerPid": process.pid, "launch": "signed bundle executable"}
        evidence["pageManagerLaunch"] = fallback
        url, token = wait_state(process, app, home, unpacked, fallback)
        verify_live_app(url, token, unpacked, receipt)
        fallback["liveManagerVerified"] = True
        page = work / "chrome-viewport.png"
        pixels = webdriver_fallback(tool, driver, url, token, home, tmp, work, page)
        return publish_image(assembler, page, output / "macos-manager-page.png", pixels, "live-browser-page")
    finally:
        stop(info.get("chromePid"), CHROME, state_file(home) / "ui-chrome")
        close_app(process)


def publish_image(assembler, source, dest, pixels, mode):
    if source.stat().st_size > 12 << 20 or source.read_bytes()[:8] != b"\x89PNG\r\n\x1a\n":
        raise Blocked("Capture was not a bounded PNG")
    with source.open("rb") as incoming, dest.open("xb") as outgoing:
        shutil.copyfileobj(incoming, outgoing)
    return {"status": "captured", "captureMode": mode, "image": dest.name, "imageSha256": assembler.digest(dest),
            "width": pixels["width"], "height": pixels["height"]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--builder", type=Path, required=True)
    parser.add_argument("--manager-source", type=Path, required=True)
    parser.add_argument("--revision", required=True)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--archive", type=Path, required=True)
    parser.add_argument("--evidence-dir", type=Path, required=True)
    args = parser.parse_args()
    if sys.platform != "darwin" or os.uname().machine != "arm64" or os.environ.get("GITHUB_EVENT_NAME") != "pull_request":
        parser.error("Mac screenshot proof runs only in the Apple Silicon PR job")
    args.builder, args.manager_source = args.builder.resolve(strict=True), args.manager_source.resolve(strict=True)
    output = args.evidence_dir.absolute()
    if output.exists() or output.is_symlink() or any(output.resolve().is_relative_to(root)
                                                    for root in (args.builder, args.manager_source)):
        parser.error("Use a new preview folder outside both source trees")
    output.mkdir()
    evidence = {"status": "blocked", "scope": "Native PR screenshot attempt"}
    try:
        with tempfile.TemporaryDirectory(prefix="manager-mac-view-", dir=output.parent) as temp:
            evidence.update(capture(args, output, Path(temp).resolve(), evidence))
    except Blocked as exc:
        evidence["reason"] = str(exc)
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        evidence["reason"] = "Screenshot attempt did not complete (" + type(exc).__name__ + ")"
    data = json.dumps(evidence, indent=2) + "\n"
    (output / "preview-screenshot-proof.json").write_text(data, encoding="utf-8", newline="\n")
    print(data, end="")
    return 0 if evidence["status"] == "captured" else 3


if __name__ == "__main__":
    sys.exit(main())
