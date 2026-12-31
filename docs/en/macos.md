# macOS (Apple Silicon)

[简体中文](../zh/macos.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

The macOS version is in development. There is no full ModAVD package to download yet, so you assemble one yourself. It runs on Apple Silicon only, with the Android 17 new engine (`next`, `arm64-v8a`).

This repository provides the CLI, HTTP API, MCP and browser manager. For the Apple Silicon desktop app, see the [ModAVD-FlutterUI connection guide](https://github.com/ModAVD/ModAVD-FlutterUI/blob/main/docs/macos-flutter.en.md).

## Preparing the root folder

Follow [Headless Next test package](https://github.com/ModAVD/ModAVD/blob/main/docs/macos/NextHeadless.en.md) in the ModAVD repository to build the CLI and assemble the root folder. The finished `sdk` contains:

| Folder | Contents |
| --- | --- |
| `sdk/emulator/` | SDK tools 37.3.10 |
| `sdk/engine-next/` | ModAVD Next or Android Emulator Preview 37.1.11 (`emulators;17204250`) |
| `sdk/platform-tools/` | `adb` |
| `sdk/system-images/` | Android 17 Google Play `arm64-v8a` system image |

- Keep `sdk/engine-next` and `sdk/emulator` side by side. Placing the engine inside `sdk/emulator` breaks Google's resource signature.
- `tools/modavd components fetch --engine next` installs only `adb` and the system image. If the engine or the SDK tools are missing, assemble them again from the pinned archives.
- Some [manager releases](https://github.com/ModAVD/ModAVDManager/releases) include `ModAVDManager-<M>-macos-arm64.zip` (`<M>` is the version) with `ModAVD.app`, `tools/modavd` and `tools/modavd-manager`. It contains no engine, SDK or standalone window.
- In a native workspace that another program binds with `WithProgram`, the two program folders stay side by side outside the workspace. The workspace's `sdk` holds only `platform-tools` and `system-images`.

## Graphical manager

Open `ModAVD.app`:

- Inside the root folder it finds that root automatically. From elsewhere, pass `--root`.
- It opens in the default browser. With `--chrome-window` it uses a separate Chrome window, or the default browser if Chrome is unavailable.
- Without a [bound standalone window](#standalone-window), instances started from the page have no window and run in the background.
- State and the Chrome profile are stored in `~/Library/Application Support/ModAVD`.
- Launching it again for the same root only reopens the page. After you close the page, the manager exits once running tasks finish.

See [command-line options](manager.md#command-line-options) for the other launch options.

## Starting and shutting down

Run this in an isolated test root with index `0` free. Without `--index`, the manager may assign a different number. If you choose another free index, use it for every instance command here and in the window example below.

```sh
./tools/modavd create --index 0 &&
./tools/modavd start 0 &&
./tools/modavd status 0 &&
./tools/modavd stop 0
```

- `&&` stops the sequence on error. If the index is taken, creation fails without starting or stopping the existing instance.
- `create` initializes the guest headlessly, syncs its data and shuts it down.
- `start` is headless by default. `--window` needs a [bound standalone window](#standalone-window). The command succeeds only once Android and the package manager are ready. After a timeout, run `start` again to adopt the same boot.
- Native workspaces have no boot watcher. If the guest reboots on its own, run `start` again.
- `stop` runs `sync`, then sends `emu kill`. Shutdown is complete once the launcher, QEMU, registration, locks and all three ports are released. If ownership cannot be verified, it reports an error and keeps the reservation. `--force` is not supported.
- Do not delete run locks or lease files by hand.

The `modavd.toml` template of an instance lists only the switches that work on macOS, currently just `captive_portal_https_url`. See [Advanced settings](advanced.md#modavdtoml). Existing files are not rewritten. `next_host_composer = "off"` in a file from another computer has no effect, and the start only logs a warning.

## Standalone window

The macOS NextDisplay window accepts at most 2400 pixels per edge and 2,592,000 pixels in total. Larger sizes such as 2560×1440 can run headless. If the window refuses to open, use `--headless` or reduce the size and cold boot. Attaching to a running instance checks the current hardware dimensions when available.

The standalone Manager component ships separately from [NextDisplay](https://github.com/ModAVD/ModAVD/blob/main/ports/macos/next-display/README.md). Install a matching `NextDisplay.app` beside `ModAVD.app` and `tools/`. The controllers use `org.modavd.manager`, `org.modavd.manager-cli` and `org.modavd.cli`. Same-team Developer ID builds discover and authenticate the window automatically, including HTTP requests from FlutterUI. For a local ad-hoc installation, verify the source first and register all four signatures with `next_display.py` as described in the display guide. Repeat after moving or upgrading the programs. If signature checks time out on removable storage, install the programs internally and select external data using `--root`.

To pair an individual CLI for development, use a native Apple Silicon cgo build.

1. Put `NextDisplay.app` in the folder of the CLI executable or in one of its subfolders.
2. Set the environment variable `MODAVD_NEXT_DISPLAY` to its path relative to the CLI's folder, for example `NextDisplay.app`.
3. Sign the CLI and `NextDisplay.app`:
   - Release signing uses Developer ID Application certificates of the same team, with the identifiers `org.modavd.cli` and `org.modavd.NextDisplay.lab`.
   - Local development can use ad-hoc signatures plus a [pairing manifest](#pairing-manifest-for-local-development).
4. Run `./modavd --json help start` and find the entry in `data.commands[]` whose `name` is `start`. If its `options[].flag` includes `--window`, the binding works.

Without a binding, a window program or a valid signature, instances still start headlessly.

### Pairing manifest for local development

Check that the test instance above was created successfully. Ad-hoc sign both products in the same trusted, isolated root folder. Then run this from the folder that contains both:

```sh
umask 077
export MODAVD_NEXT_DISPLAY=NextDisplay.app
label=$(python3 -B -I - <<'PYTHON'
from pathlib import Path
import os, re, secrets, subprocess
root = Path(subprocess.check_output(["getconf", "DARWIN_USER_TEMP_DIR"], text=True).strip()).resolve()
assert root.is_relative_to("/private/var/folders") and root.stat().st_uid == os.getuid()
def digest(name):
    data = subprocess.check_output(["codesign", "-d", "--verbose=4", name], stderr=subprocess.STDOUT)
    return re.search(rb"(?m)^CDHash=([0-9a-f]{40})$", data)[1]
pair = digest("./modavd") + b"\n" + digest("NextDisplay.app") + b"\n"
label = secrets.token_hex(8)
with (root / ("mv.peer." + label)).open("xb") as f:
    f.write(pair)
print(label)
PYTHON
) && export MODAVD_NEXT_PEER_MANIFEST="$label" &&
./modavd --json help start &&
./modavd --json start 0 --window &&
./modavd --json status 0
```

The manifest is `mv.peer.<label>` in the system's user temporary folder, readable and writable only by you. Generate it again after every rebuild. Set `MODAVD_NEXT_PEER_MANIFEST` to the short label only. Do not use a digest, token or path as the label.

Later commands need the same manifest. Once all windows are closed, delete it and unset both variables.

### Window commands

With a matching NextDisplay build, `set <i> --show-window-fps on` shows the number of new frames presented by Metal each second. This applies when opening a new window. Use the Window menu to toggle it for the current session. A static screen can show zero.

| Command | Behavior and result |
| --- | --- |
| `start <i> --window` | Starts the instance headlessly or adopts it, verifies the process, lease, boot ID and first heartbeat, then opens the window. An open window is only activated. On success `data.instance.window=true` and `window_pid` is the window process. |
| `start <i> --headless` | Starts headlessly and leaves an open window alone. |
| `status <i>`, `list` | Read `data.window` or `data.instances[].window`. The value stays true while the window is hidden or reconnecting its picture, as long as the grant and heartbeat are valid. |
| `window <i> show\|hide\|detach` | Shows or opens, temporarily hides, or closes the window. Hiding or closing it does not shut down the instance. |
| `start <i> --window --launch <package> [--wait]` | Opens the app once the window is ready. See [`start`](cli.md#start) in the CLI reference. |
| `stop <i>` | Revokes the window's grant, then syncs and shuts down. |

## Shared frames and text input

Only the verified ModAVD build (`modavd-17124834`) receives `-share-vid`. Patched builds also batch Vulkan descriptor set updates to reduce synchronous waits on render threads. This takes effect on the next cold boot. The Google Preview keeps using ADB screenshots. Install the matching signed `extras/libmodavd_extras.dylib` beside the manager. For ad-hoc builds include it in the local registration. After a restart check `live_screenshots` and `live_touch` in `/api/info`. The local MaaFramework 6 export uses a private binding and reattaches on restart. Re-export after replacing the instance or moving its folder.

For Chinese text, package the exact `extras/modavd-ime.apk` pinned by the manager. Choose an editable field in Android. The manager checks the input method, APK digest and guest socket ownership before forwarding text. While the standalone window is attached, use that window for typing. If a commit cannot be confirmed, check the field before typing again.

## Updates

Use a [Next update ZIP](../macos/MACOS.en.md) with `sdk/engine-next`, `NextDisplay.app` and the manager. Keep the existing SDK tools in `sdk/emulator`. A Classic archive cannot update this layout. Remote checks depend on a compatible published asset. Verify and renew the local registration after an ad-hoc update changes any paired signature.

In a compatible root folder, pass `--package ZIP --sha256 HEX` together when specifying a signed local full package for `update prepare` or `update install`. `ZIP` is the file path. `HEX` is the 64-character hexadecimal SHA-256 digest obtained from an independent, trusted source.

## Not supported yet

- Copying, exporting and importing instances, and choosing where an instance is stored.
- The disk commands `trim`, `compact` and `reclaim`, and enlarging the data disk of an existing instance. `disk <i> info` works.
- Per-app proxy, app keepalive, app root access, key mapping and diagnostic mode.
- Device presets, custom CPU and GPU names, and setting an instance's language and time zone.
- Phone access, boss keys, the tray and importing games.
- Software rendering. `next_render_mode` in `modavd.toml` must be `"auto"` or `"hardware"`. With `"auto"`, `hw.gpu.mode` in `config.ini` must be `host`.

## How it works

Each boot pins its folders, programs and ports, then records `intent`, `launching`, `bound` and `ready` in order. Both private ADB servers must point to the same guest. `stop` checks the boot ID again and records `draining` before it sends `emu kill`. The private ADB servers stay up for other instances in the same workspace.

The engine always starts headless. The standalone window connects after the boot:

- **Signature checks**: `start --window` verifies the signature before the boot and confirms the binding again before it launches a new window. `window show` verifies once, before it launches a window or sends a command to an open one. `list` and `status` do not scan the app bundle; they check the live process, the lease and a mutual signature challenge.
- **Folder permissions**: The selected root folder may be a symbolic link. The Manager resolves it when opening the workspace. Private files and directories in the runtime tree cannot be symbolic links. All five levels of `Library/Caches/TemporaryItems/avd/running`, which holds the discovery records, must belong to the current user. At startup, old 0755 folders are tightened to 0700. Folders writable by other users, links and a shared private home block the start.
- **Opening a window**: The window first replies `Preparing`. The manager polls `Status` until `Ready`, saves the grant and then commits it. An expired wait returns `timeout`, and canceling returns `canceled`. A failure before the handoff clears this launch's unsent record, so you can retry at once. If a receipt is lost, the manager queries the original session and never sends the credentials again.
- **Connection**: `window_protocol=1` uses private Unix sockets. Every connection authenticates both sides by audit token and code signature. The first handoff carries a one-time credential and a read-only heartbeat descriptor. The optional `commit-v1` stream uses a separate private socket for text and acknowledgments. After the CLI exits, a separate `/bin/cat -u` forwards only the fixed boot ID output stream.
- **Disconnection**: Input is bound to one process and boot. The window closes when the stream ends or when no valid heartbeat arrives for 3 seconds while the host is awake. If the connection dropped during sleep, reopen the window with `window <i> show`. After a window was force-quit, reopening it or stopping the instance reclaims the sockets and input lock it left behind. While the picture reconnects, input is paused until the first new frame.
- **Shutdown**: `stop` sends `Revoke` to the window. If this cannot be confirmed, it logs a warning and continues to sync and shut down. Afterwards it removes only the records of windows from this boot that have exited.
