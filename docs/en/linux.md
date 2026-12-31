# Linux x64 (experimental)

[简体中文](../zh/linux.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

Linux x64 supports only the Android 17 Next engine (`next`). Only the back end is shipped here: the CLI (including MCP) and `modavd-gui`. `modavd-gui` provides the HTTP API and the manager page, which opens in your default browser. Desktop front ends come from the community. On Linux, use [FlutterUI](https://github.com/ModAVD/ModAVD-FlutterUI).

There are two downloads:

- **Standalone manager**: Choose a [manager release](https://github.com/ModAVD/ModAVDManager/releases) with a `linux-x64.zip` attachment, verify it against the same release's `SHA256SUMS.txt` and unpack it. The ZIP does not include the SDK, engine, image, Fishtank or FlutterUI. Download it again to get a new version.
- **Linux x64 full package**: Choose a version with `ModAVD-<version>-linux-x64.tar.gz` on the [ModAVD releases page](https://github.com/ModAVD/ModAVD/releases). It does not include the SDK, engine or image either. You can update it later in the manager's Settings, see [Linux full package](maintenance.md#linux-full-package).

Start with `./modavd-gui --root <existing-root>`, or check the setup with `./modavd --root <existing-root> check`. Neither program needs GTK or any other library. A manual SDK has no package version: the home page does not substitute the SDK or Preview engine build, and no package update is looked up online.

> [!WARNING]
> **Keep existing instances when upgrading.** Shut them down with the previous manager and back up their data. Preview uses `userdata.img` and cannot directly boot older instances with `userdata-qemu.img` or its overlay. Create a new Next instance. The manager leaves old disks in place without converting or deleting them.

## Requirements

| Purpose | Requirement |
| --- | --- |
| Building | Go `1.26.5` or later (see the `toolchain` line in `go.mod`) |
| Running instances | Readable `/proc`, KVM access (`/dev/kvm`) for the current user, and sufficient free disk space |
| Force termination | Kernel support for `pidfd_open` and `pidfd_send_signal` (Linux 5.3+ and permitted by system policy) |

> [!WARNING]
> If `pidfd_open` or `pidfd_send_signal` is unavailable, the manager refuses to force-terminate processes rather than signaling a bare numeric PID.

## Building

Use `build.sh` in the repository root. Outputs default to `out/linux-x64` (override with `OUT_DIR`):

```sh
./build.sh      # build both cli and gui
./build.sh cli  # out/linux-x64/modavd
./build.sh gui  # out/linux-x64/modavd-gui
```

Both programs are static builds (`CGO_ENABLED=0`) and need no C compiler or graphics library:

- **`modavd`**: The CLI, including `modavd mcp`.
- **`modavd-gui`**: The HTTP API and the manager page.

## Preparing the root folder and SDK

1. Create a **separate, existing, writable** root directory.
2. Place the following official components under `<root>/sdk/`, or point `sdkRoot` in `mas-avd.json` to an existing SDK directory:
   - Linux Emulator `37.3.10`
   - `platform-tools`
   - Android 17 (API 37) Google Play `x86_64` system image in `system-images/android-37.0/google_apis_playstore/x86_64/`

Linux Next also requires the official Linux x64 Android Emulator Preview 37.1.11 (SDK package `emulators;17204250`, QEMU 11.0.2). Copy the entire contents of the preview archive's `emulator/` directory into `sdk/emulator/engine-next/`, preserving the directory structure and executable permissions. Use the same layout under `sdkRoot` for an external SDK. The manager launches only Preview. The regular SDK supplies dependencies such as `qemu-img`.

```text
sdk/emulator/
├── emulator
├── qemu-img
├── source.properties
└── engine-next/
    ├── emulator
    ├── emulator-check
    ├── source.properties
    ├── bin/qemu-system-x86_64
    └── …
```

Prepare the SDK manually on Linux. Use `components status` to check it; automatic downloads via `components fetch` are not available.

## Command line and MCP

Run these commands in the extracted directory or `out/linux-x64/`. Set `ROOT` to your actual root folder. The example assumes the new instance has index `0`.

```sh
ROOT="/path/to/ModAVD"
./modavd --root "$ROOT" check
./modavd --root "$ROOT" create
./modavd --root "$ROOT" list
./modavd --root "$ROOT" start 0 --headless
./modavd --root "$ROOT" status 0
./modavd --root "$ROOT" stop 0
```

- **ADB behavior**: Uses the root's private ADB server by default and does **not** register instances with port `5037` unless `mas-avd.json` explicitly sets `"shareDefaultAdbServer": true`.
- **Vulkan check**: `check` reports Vulkan as untested (non-blocking) on Linux rather than running the Windows `vulkan-1.dll` probe. Inspect the emulator log to confirm the active renderer.
- **Android log**: Linux does not save logcat in the background. To read the log of a running instance, run `./modavd --root "$ROOT" adb 0 -- logcat -d`. Desktop front ends can read the Android log and the crash records on demand through the HTTP API.
- **Disk usage**: `disk 0 info` shows the size and usage of the data disk.
- **Problem reports**: `report-config` prints the computer's configuration. `collect-info` packs logs and configuration into a zip. `--bugreport` works only on Windows. See [Checks and diagnostics](cli.md#checks-and-diagnostics) for what is collected.
- **MCP server**: Run `./modavd mcp --root "$ROOT"`. See [MCP server](mcp.md) for client configuration.

Each start also does the following:

- **Clears old logs**: It keeps the latest 10 logs of each kind and 3 failed-boot folders per instance, and at most 512 MiB for the whole root. Logs being written are never deleted. If the manager cannot tell whether a log is in use, it keeps the log until a later start.
- **Adjusts Android settings**: It hides crash and not-responding dialogs, stops the adb authorization from expiring after 7 days and lets apps install APKs. Apps you changed yourself are left alone. None of this needs root. A step that fails is only logged and runs again at the next start.

The `modavd.toml` template of an instance lists only the switches that work on Linux. Existing files are not rewritten. See [Advanced settings](advanced.md#modavdtoml) for each switch.

On supported AMD hosts, each instance can opt into [single CCD affinity](instances.md#single-ccd-affinity). Linux uses OS scheduling by default. The manager reads the topology from sysfs and checks QEMU’s KVM vCPU descriptors against per-thread guest time. Incomplete thread or cache information prevents binding.

See the [CLI reference](cli.md) for all commands and options.

## Opening the manager

Run the manager:

```sh
./modavd-gui --root "$ROOT"
```

| Mode / flag | Behavior |
| --- | --- |
| Default (with `DISPLAY` or `WAYLAND_DISPLAY`) | Opens FlutterUI if you run the `modavd-gui` in the root folder of a full package that includes it. Otherwise opens the local login file in the default browser with `xdg-open`. Running it again reopens the page. While FlutterUI is open, no second one is started. |
| FlutterUI cannot start, or fails right after it opened | Falls back to the default browser. |
| `--browser` | Opens the default browser instead of FlutterUI, also when the manager reopens after an update. |
| `--no-window` | Opens neither FlutterUI nor a browser and prints the local login file URI. |
| Neither `DISPLAY` nor `WAYLAND_DISPLAY` set | Treated as headless: prints only the local login file URI, and starting an instance from the web page automatically selects headless mode. |

After the manager opens FlutterUI, it keeps running, also while FlutterUI is minimized. About 5 seconds after you close FlutterUI, the manager finishes running jobs and exits. In the browser, it finishes running jobs and exits 60 seconds after the last page was closed.

Screenshots go to the pictures folder set by your desktop (`user-dirs.dirs`), for example `~/Bilder` on a German desktop. The downloads folder is found the same way. If none is set or the folder is missing, the manager uses `~/Pictures` and `~/Downloads`.

> [!CAUTION]
> The manager's state and the login file live under `${XDG_CACHE_HOME:-$HOME/.cache}/ModAVD`, which must be owned by the current user with mode `0700`. Do not share the login file; it contains the session token and is deleted on exit.

## Instance windows and graphics

Linux Next launches Preview with `-no-window -no-qt`. To open an instance window from the manager or with `start 0 --window`, install Linux Fishtank and its bundled files including `lib64/` under `<root>/ui/fishtank/`. The `fishtank` file must be executable and X11 or XWayland must be available. A windowed start reports an error if the component is missing. You can still create instances and use `start 0 --headless`. If the instance is already running, `start 0 --window` and `window 0 show` only open or reuse its separate window. `window 0 detach` closes only the window and leaves Android running. Run `info 0` to see the engine and window process IDs.

To edit key mappings in the window, install the CLI from this build as `<root>/modavd` and keep it executable. Open the target app, press F10 or click the keyboard button in the title bar, add a control and choose Save and enable. Fishtank calls the manager to save the instance's `modavd-keymap.json`. Use `keymap get 0` to verify the result.

A target above 60 Hz, such as `set 0 --fps 144`, sets both the minimum and peak Android refresh rates at the next cold boot. Returning to 60 Hz or lower restores the original settings at the next cold boot unless you or an app changed them.

Older backups contain only the original settings. On the first upgrade, the manager also recognizes matching minimum and peak rates in the old format (a supported integer above 60 Hz written as `144.0`, for example). It treats manually set values in that same format as its own on this upgrade. It preserves other changes.

Reopening a window does not apply pending changes. Actual frame rates depend on the app and hardware.

With the instance off, set `next_render_mode` under `[emulator]` in its `modavd.toml`. `"hardware"` renders with the graphics card. `"software"` uses only the processor, which is slow. Left out or `"auto"`, it follows `hw.gpu.mode` in `config.ini`, which is hardware rendering for a new instance. Both windowed and headless launches use this setting. Run `info 0` after a cold boot to check the detected renderer.

Google Play instances with hardware rendering can choose the graphics backend. The default is Vulkan. If the picture of a game is corrupted or it crashes, try OpenGL:

- Choose it under **System** in the instance settings, or run `set 0 --graphics-backend opengl`. `--graphics-backend vulkan` goes back to the default. It takes effect on the next cold boot, which also detects the renderer shown by `info 0` again.
- OpenGL needs verified [KernelSU files](#device-profiles-and-arm64-translation) and loads KernelSU at startup. This **gives the guest ADB shell root access**. Apps receive no grant by default. The first use takes one extra automatic cold boot.
- OpenGL cannot be chosen with `next_kernelsu = "off"`. An instance that already has it then boots with Vulkan.
- With OpenGL, custom GPU vendor and renderer names stay saved but are not applied.
- A backend chosen in version 0.61 is saved in `config.ini`. It stays in effect while `modavd.toml` leaves the setting out or says `"auto"`.

See the [CLI reference](cli.md#start) for starting a game and waiting for it to exit with `modavd start <i> --window --launch <package> --wait`.

## Device profiles and ARM64 translation

The full Linux x64 package includes Digitalis and KernelSU in `ui/flutter/data/engine-next/`. Once the Android SDK and image above are ready, the manager can use both components, even with an external `sdkRoot`. Package updates replace them together and preserve your SDK files. KernelSU runs inside Android and **gives the guest ADB shell root access**. Apps receive no grant by default. To disable it, set `next_kernelsu = "off"` under `[guest]` in the instance's `modavd.toml` and cold boot.

Recent Intel processors (12th-generation Core, for example) have IBT (Indirect Branch Tracking) protection, and since Linux 6.18 KVM passes it on to the Android guest. With the ModAVDKernelSU v1.0.0 module this crashes the guest kernel, and Android restarts in a loop ([ModAVD#1045](https://github.com/ModAVD/ModAVD/issues/1045)). A manager that uses this module asks KVM before each start. On such a computer, instances with `next_kernelsu` omitted or set to `"auto"` start without KernelSU and use the Google translator, with a notice. Instances pinned to `next_translator = "digitalis"` then use Google too, without an error. If they chose the OpenGL graphics backend, they use Vulkan instead. Instances set to `next_kernelsu = "on"` still load it, with a warning, and the start fails at once if the kernel keeps crashing. Once the manager uses a fixed module, the default setting loads KernelSU again.

For a standalone manager, FlutterUI preview or older package without these files, place `ksuinit`, `ksud` and `kernelsu.ko` in `emulator/engine-next/kernelsu/3.3.2/android16-6.12/` in your SDK. Translation and device profiles work without `manager.apk`. Linux Next uses the system model by default. Experimental device profiles require a Play image, a matching kernel and verified KernelSU files.

Back up the instance and explicitly set `next_kernelsu = "on"` under `[guest]` in its `modavd.toml`, then choose a preset. A preset changes the reported Android manufacturer, brand and model. It cannot change hardware or guarantee higher frame rates.

The iQOO 13 (vivo V2408A) preset is available on Linux only. A device module installed by an older package keeps working without a reinstall. If that module predates iQOO 13, the first cold boot after you select it restarts once more to update the module.

You can set CPU and GPU names without choosing a device. Enter them in the device panel or fill in the selected model’s suggested names and edit them. Switching models keeps your edits. Clear a field and cold boot to restore the image default. These names affect Android Build SoC fields and ANGLE OpenGL ES queries across the instance, not clocks, thermal controls or Vulkan devices. Apps may change graphics quality or render incorrectly. Avoid private information: names appear in the configuration and launch arguments. A custom GPU vendor or renderer pauses renderer detection. Clear both and cold boot to recheck changed graphics settings.

Android 17 x86_64 Google Play instances prefer [Digitalis](#digitalis) for ARM64 translation by default. Auto falls back to the stock Google translator when Digitalis is unavailable.

On Linux Next with an Android 17 x86_64 Play image, Arknights may freeze at the splash screen. If the log shows a segmentation fault in `solist_get_head` in `linker64` on `pool-3-thread-1`, try setting `next_kernelsu = "on"` and `next_linker_alias = true` in the same section. Symbol aliases are off by default and use the KernelSU files above. You can use them without a device preset or Digitalis. On cold boot, the instance mounts its own copy of `linker64` with legacy symbol aliases. The shared system image and game files stay unchanged. Set `next_linker_alias = false` and cold boot to restore the stock `linker64` while keeping the device preset and Digitalis active.

Installing a device preset, custom names, Digitalis, symbol aliases and the OpenGL graphics backend together for the first time takes just one extra automatic cold boot. Any of these features gives root access to the guest ADB shell. Apps have no grant by default. Games may restrict this environment. Setting `next_kernelsu = "off"` and cold booting restores the original boot image and leaves installed guest files in place.

### Digitalis

The default `auto` setting loads KernelSU for verified [Digitalis](https://github.com/ModAVD/ModAVDDigitalis) without requiring a device preset. The manager does not download components at startup. Auto requires a match with the Digitalis entry in the package manifest. If there is no manifest or no such entry, Auto accepts only the official v1.2.5 release.

Start at step 3 if your package includes these components. If you also installed Digitalis manually, Auto prefers the bundled version. Explicit `"digitalis"` prefers the copy in your SDK.

1. Shut down the instance, back it up and put the KernelSU files in place as described above.
2. Download the ZIP and `SHA256SUMS.txt` of the same version from the [ModAVDDigitalis v1.2.5 release](https://github.com/ModAVD/ModAVDDigitalis/releases/tag/v1.2.5) into an empty directory. Verify and unpack them there. `ROOT` is your actual root. If the SDK is not in its `sdk/` directory, use the actual path. When changing versions, delete the old `digitalis` directory first.

   ```sh
   component="$ROOT/sdk/emulator/engine-next/digitalis"
   sha256sum -c SHA256SUMS.txt &&
     unzip modavd-digitalis-*.zip -d "$component" &&
     (cd "$component" && sha256sum -c SHA256SUMS)
   ```

3. Under `[guest]` in the instance's `modavd.toml`, omit both `next_kernelsu` and `next_translator` or set them to `"auto"`. Cold boot to check each file. On first install or after a component change, the manager cold boots once more and verifies the library and ARM64 runner in `zygote64`.
4. If files are missing or fail verification, Auto starts directly with Google. If installation or verification in the guest fails, the manager cold boots once more with Google. This fallback applies to the current start only. The next cold boot checks the components again.

Set `next_translator = "google"` for stock translation. Set `next_kernelsu = "off"` to disable KernelSU and Digitalis together. Explicitly setting `next_translator = "digitalis"` allows a custom build that passes the per-file checks, with a warning at startup. A broken or inactive component then causes an error. The exception is a start [without KernelSU because of IBT](#device-profiles-and-arm64-translation), which goes on with the Google translator. Changes take effect on the next cold boot.

## Limitations

- The manager page and the emulator windows are separate.
- The emulator window can be opened and closed, but not hidden.
- The manager page has no key mapping. Set it up in the emulator window.
- Components cannot be downloaded online with `components fetch`.
- A full package is updated only from the manager and downloaded whole each time. The command line has only `update status` and `update check`. When an automatic update is not possible, do not unpack the new package over the old one. Follow [Updating the Linux full package by hand](maintenance.md#updating-the-linux-full-package-by-hand).
- The execution bridge, app root grants and guest library patches are unavailable.
- Instances cannot be copied, exported or imported, and you cannot choose where an instance is stored.
- Disks can only be inspected with `disk <i> info`. `trim`, `compact` and `reclaim` are not supported. The data disk of an existing instance cannot be enlarged.
- Per-app proxy, app keepalive, diagnostic mode and setting an instance's language and time zone are not supported yet.
- Phone access, boss keys, the tray and importing games are not supported yet.
- Linux Vulkan probing is not implemented; check the emulator log for renderer details.
- Most host scheduling and guest optimization switches target Windows; see [Advanced settings](advanced.md).
