# Experimental Unity runtime frame-rate diagnostic (QA8 only)

This directory is a manually invoked proof of concept, **not a shipped game compatibility feature**. It is not invoked by ModAVD Manager, the Flutter UI, the boot watcher, or CI. Run only on an explicitly authorized disposable `HighFPS-QA` instance, never a normal game account or user instance. It neither installs nor modifies an APK and does not install root, disable security, hook engine routines or evade protection checks. Do not use it if game security measures are active; the observed known module-name checks are not a complete detection mechanism. Stop on any security rejection. Do not rename or hide the debugger or change security settings to get a test working.

The adapter is original code using Frida's documented APIs to resolve **only** `Application.get_targetFrameRate` and `Application.set_targetFrameRate` via IL2CPP's exported resolver. It checks the underlying addresses are executable locations in the loaded Unity module, calls them on `UnityMain`, requests 240, reads back the value, and restores the initial target. `Process.runOnThread()` can interrupt non-reentrant code; this is a bounded, disposable-VM experiment, not a stable production interface. On a timeout/crash or unverified restore, stop the QA game and VM; do not retry attachment on an active game process.

## Observed result (initial screen only)

An unmodified CN Azur Lane 9.8.3 APK (`com.bilibili.azurlane`, SHA-256 `0530e2188fba8402fd912333245e7f6507d413c47e1ea5df06e2161ad33a7e5e`) was tested before accepting the publisher agreement and without logging in. Android's active render rate was 240.00005 Hz. All three four-second traces are from one process; FPS was computed from event count and inter-event interval, not a window overlay:

| Native target | EGL swaps/s | Vulkan presents/s | Display presents/s |
|---:|---:|---:|---:|
| 30 (before) | 29.84 | 29.84 | 30.09 |
| 240 (adapted) | 195.25 | 195.24 | 194.81 |
| 30 (restored) | 29.59 | 29.60 | 29.84 |

These are actual application submissions, not host-generated frames; they do not establish frame-content uniqueness, battle-scene performance, game simulation speed, or compatibility after the agreement screen. This is not a general third-party game unlock, and no production/gameplay claims are made. The APK, the trace files, the Frida binaries, and credentials are not included.

## Manual dependencies and scope

- Windows x64, Python 3.10+; official Frida 17.32.1 wheel installed into a dedicated virtual environment from the hash-pinned requirements. No package auto-install in the harness.
- The separately obtained, official Android x86_64 Frida server, same version. [Release](https://github.com/frida/frida/releases/tag/17.32.1), [asset](https://github.com/frida/frida/releases/download/17.32.1/frida-server-17.32.1-android-x86_64.xz). SHA-256 of the compressed asset: `8f3ae0a4218fb02122ff5a193597d65c301538010ecceaa30b6e2a342c6dd2bb`; decompressed server: `b1b2eadc628290ceec15b16b9baf02d18a907a0ca90f17351a05486a55111ec4`. Keep both outside the repository. Verify `Get-FileHash -Algorithm SHA256 -LiteralPath <file>` before any use; see https://frida.re/docs/android/ for the standard server setup, without any concealment guidance.
- Existing disposable Next/Android API 37 QA8, AVD name `mas_8` and display name `HighFPS-QA`, 240 Hz, private ADB server `127.0.0.1:20050` and serial `emulator-20080`. The root path, instance configuration, existing built-in `su 0` access and SELinux enforcing state are checked. Never enable root solely to defeat a game protection restriction.
- The exact original APK installed through normal Android installation, still at the initial agreement activity. Do not accept the agreement or sign in on someone else's behalf. No customer data or existing game instance.

Create the venv outside the repo and install the pinned wheel (on Windows x64):

```powershell
python -m venv <dedicated-venv>
& <dedicated-venv>\Scripts\python.exe -m pip install --require-hashes --no-deps -r requirements.txt
```

The QA operator must first confirm the isolated root/instance and exact process, use the existing supported root to start the official server with its normal `frida-server` filename listening only on guest `127.0.0.1:27042`, and create the exclusive ADB loopback forwarding for that one serial. No server startup is performed by this script. The forwarded host port must map to `emulator-20080 tcp:<port> tcp:27042` through the QA root's own ADB server. Choose a separate pre-existing output folder outside the repository. Then run:

```powershell
& <dedicated-venv>\Scripts\python.exe -B run_game_qa.py --qa8-approved --qa-root <ModAVD-root> --out-dir <QA-output-dir> --forwarded-port <port>
```

The harness checks APK identity, package/process, agreement-only screen, loaded module markers and forward before attachment and repeated samples. It always attempts detachment and restoration where still safe. The QA operator must remove the exact ADB forward, stop/remove the temporary server from the isolated guest, and stop the QA instance, preserving other devices. Do not share raw trace files without verifying their content and audience.

## Offline checks

```powershell
python -B -m unittest -v test_run_game_qa.py
node test_adapter.cjs
```

These tests use fake ADB and mocked Frida APIs. They do not interact with any process or emulator, and do not independently establish game compatibility. For standard Unity applications you control, prefer the documented [source-level high-refresh component](../../../docs/high-refresh-apps.en.md).
