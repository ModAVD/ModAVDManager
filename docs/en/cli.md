# Command-line reference

[简体中文](../zh/cli.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

```text
modavd [--root <dir>] [--json] [--quiet] [--verbose] <command> [args]
```

`modavd` refers to `.\tools\modavd.exe` in the Windows package or `./modavd` in the Linux build directory. On Windows `ModAVD.exe` runs these commands too, [with a few exceptions](manager.md#command-line-options). `modavd help` lists only the commands that work on your build and platform, and `modavd help <command>` shows the options of one. A command that is not listed can still be run and answers why it is not supported.

Jump to: [Queries and help](#queries-and-help) · [Instance lifecycle](#instance-lifecycle) · [Start, stop and launch](#starting-stopping-and-launching-apps) · [Apps and guest tools](#apps-and-guest-tools) · [Disk management](#disk-management) · [Checks and diagnostics](#checks-and-diagnostics) · [Components and updates](#components-and-updates) · [Machine-readable output](#machine-readable-output-and-contracts) · [Exit and error codes](#exit-codes-and-error-codes)

## Global conventions

| Global flag | Description |
| --- | --- |
| `--root <dir>` | ModAVD root folder. Falls back to `MODAVD_ROOT`, then the executable's directory or its parent. |
| `--json` | Writes exactly one JSON envelope line to stdout and NDJSON logs/progress to stderr. |
| `--quiet` | Logs warnings and errors only (`Warn` and above). |
| `--verbose` | Logs debug messages (`Debug`) and underlying error causes. |

- Global flags work before or after a command, except that passthrough arguments for `adb` and `shell` must follow the command's own flags.
- Instance indices `<i>` accept `3` or `mas_3` (`0–9`, excluding reserved index `5`).
- Memory sizes accept `6144`, `6144M` or `6G`.
- Set `MODAVD_LANG=en` or `zh-CN` to override human-readable output language for one run (`--json`, `adb`, `mcp` and `shell` guest output are unaffected).

## Queries and help

| Command | Syntax | Description |
| --- | --- | --- |
| `list` | `modavd list` | Lists all instances with status, ADB address, ports and settings. |
| `info` | `modavd info <i>` | Full details for one instance (ports, shared memory, config, paths). |
| `status` | `modavd status <i>` | Current runtime status, startup step and creation progress. |
| `layer-fps` | `modavd layer-fps <i> [--json]` | Measure a foreground layer’s presentation rate. Keep one app full screen for about 3 seconds. |
| `usage` | `modavd usage` | Reports allocated space for instances (including verified external instances), components, caches, logs and other files, plus free space on the drive containing the bundle. Skips symlinks and reparse points. |
| `servers` | `modavd servers` | Ensures both the private and script ADB servers are running. |
| `version` | `modavd version` | Shows the running manager version, protocol version and Go version, not the package version. No root required. |
| `mcp` | `modavd mcp` | Starts the stdio [MCP server](mcp.md). |
| `help` | `modavd help [command]` | Prints help for all commands or a single command. |

Run `modavd layer-fps 0 --json` on a running instance with an Android image that reports presentation timestamps for one foreground SurfaceView. Keep the same app full screen for about 3 seconds. Retry if the layer changes, the sample has gaps or fewer than two new frames appear.

`present_fps` divides the new presentations (`presented`) by the sample duration (`seconds`). The range from `fps_low` to `fps_high` accounts for endpoint query times and clock precision. `intervals` counts gaps between consecutive new presentations and `p95_ms` gives their 95th percentile in milliseconds. `display_hz`, `render_hz` and `sf_period_hz` report the virtual display rate, system rendering rate and the rate derived from the SurfaceFlinger period. Sampling leaves frame rate settings unchanged. Presentation timestamps cannot tell how often the game updates its logic.

## Instance lifecycle

### Engine resource limits

| Setting | Classic engine (`classic`) | Next engine (`next`, Android 17) |
| --- | --- | --- |
| Memory | `3072 / 4096 / 5120 / 6144 / 8192 MB` (default `6144`) | Any integer `1024–8192 MB` (default `6144`) |
| CPU cores | `2 / 4 / 6` (default `6`) | Any integer `1–6` (default `6`) |
| Frame / refresh rate | `15 / 30 / 60 Hz` (default `60`; other values round down, >60 becomes 60) | `15 / 30 / 60 / 75 / 90 / 100 / 120 / 144 / 165 / 180 / 200 / 240 / 280 / 300 / 360 / 480 / 500 Hz` (default `60`; legacy `1–1000 Hz` kept until changed) |

### `create`

**Purpose**: Create one or more instances, boot headless once to finish initialization, and shut down cleanly (see [Creation progress](#creation-progress)).

**Syntax**:

```text
modavd create [--index N | --count N] [--title T] [--storage-dir DIR] [--memory 6G] [--cpu N]
              [--data-gb auto|N] [--data-encryption encrypted|none] [--fps F] [--resolution 1080|720|WxH] [--dpi auto|N]
              [--orientation landscape|portrait] [--language host|preserve|tag]
              [--timezone host|preserve|IANA]
              [--engine next] [--stock-installer] [--timeout 1200]
modavd create --resume N
```

| Option | Default & notes |
| --- | --- |
| `--index N` | Explicit index; omitted picks the first free slot after the highest index (then earlier gaps). |
| `--count N` | Batch-create `1–9` instances (mutually exclusive with `--index` and `--resume`); reserves slots upfront, and one failure does not stop the rest. |
| `--title T` | Display name (batch mode appends ` 1`, ` 2`, …). |
| `--storage-dir DIR` | Choose an [instance storage location](instances.md#instance-storage-location) on a fixed local NTFS or ReFS drive when creating or cloning a Windows Next instance. Automatic selection skips occupied names. Omit to use the `avd` folder in the bundle. |
| `--memory M` / `--cpu N` / `--fps F` | See [Engine resource limits](#engine-resource-limits) above. |
| `--data-gb auto\|N` | `auto` (default, 256 GB sparse) or fixed `16–512` GB. See [Data disk](instances.md#data-disk). |
| `--data-encryption` | Windows Next Play instances default to unencrypted `/data` (`none`). Use `encrypted` at creation to opt in to encryption. Omit on other platforms. |
| `--resolution 1080\|720\|WxH` | Defaults to `1080` (1920×1080). Choose `720` (1280×720) or a [custom size](instances.md) such as `1600x900`. |
| `--dpi auto\|N` | `auto` (follows resolution) or `160 / 240 / 280 / 320 / 400 / 480`. |
| `--orientation` | `landscape` (default) or `portrait`. |
| `--language` / `--timezone` | Windows only; applied once at first boot. See [Language and time zone](instances.md#language-and-time-zone-windows). |
| `--engine` | New instances use `next` only (default, Android 17 Google Play). Windows still runs existing Classic instances. macOS and Linux support Next only. |
| `--no-bridge` | Accepted for old Windows scripts only. Has no effect when creating a Next instance. |
| `--stock-installer` | Windows only: the new instance uses Android's own [package installer](instances.md#package-installer-next-engine) instead of InstallerX. |
| `--timeout seconds` | Total initialization timeout, default `1200` (shuts down cleanly and marks `create_failed`). |
| `--resume N` | Redo initialization for a failed creation (cannot be combined with other options). |

**Examples**:

```powershell
modavd create --title "Arknights" --cpu 4 --memory 4096 --fps 60 --resolution 1080
modavd create --count 2 --title "Worker" --resolution 720
modavd create --resume 2
```

### `set`

**Purpose**: Modify instance settings (at least one flag required). Diagnostics and boss key apply immediately; all other changes take effect on the next boot.

**Syntax**:

```text
modavd device-options <i>
modavd set <i> [--title T] [--memory M] [--cpu N] [--fps F] [--resolution 1080|720|WxH]
               [--dpi auto|N] [--orientation landscape|portrait] [--data-gb auto|N]
               [--language host|preserve|tag] [--timezone host|preserve|IANA]
               [--diagnostics on|off] [--sound always|window|off]
               [--app-keepalive on|off] [--boss-key combo|none]
               [--next-translator auto|google|digitalis] [--graphics-backend vulkan|opengl]
               [--show-window-fps on|off] [--smart-memory-optimization on|off] [--device-profile ID]
               [--next-installer auto|installerx|stock]
               [--frame-generation off|fsr|xess|dlss] [--frame-multiplier N]
               [--super-resolution off|1080p|1440p|2160p]
               [--soc-manufacturer NAME] [--soc-model NAME] [--gl-vendor NAME] [--gl-renderer NAME]
```

| Option | Description |
| --- | --- |
| `--data-gb auto\|N` | Grow-only; preserves game data. Next requires shutdown and KernelSU enabled. See [Data disk](instances.md#data-disk). |
| `--sound` | `off`, `window` (windowed starts only; default for new instances) or `always` (alias `on`). |
| `--app-keepalive` | `off` (default; kills background third-party apps after 60 s) or `on`. |
| `--diagnostics` | Windows only: `on` or `off` (immediate; `off` trims logs right away). See [Diagnostic mode](manager.md#diagnostic-mode). |
| `--boss-key` | Windows only: global shortcut (e.g. `Ctrl+Alt+Shift+1`) or `none` (immediate). See [Boss keys](manager.md#boss-keys-and-the-system-tray). |
| `--next-translator` | ARM64 translator for Next on Windows and Linux. Takes effect on the next cold boot. See [advanced settings](advanced.md#modavdtoml) for defaults and requirements. |
| `--graphics-backend` | Google Play instances of Next on Linux only, with hardware rendering: `vulkan` (default) or `opengl`. Takes effect on the next cold boot. `opengl` loads KernelSU, which gives the guest `adb shell` root access. See [advanced settings](advanced.md#modavdtoml). |
| `--show-window-fps` | Next on Windows and Linux only: `off` (default) or `on`, shows the Android frame rate in the window. Takes effect when the window is reopened. |
| `--smart-memory-optimization` | Next on Windows only: `off` (default) or `on` (immediate). Uses less memory, but games may stutter. |
| `--next-installer` | Package installer of Google Play instances on the Windows Next engine: `installerx` installs InstallerX-Revived (or updates an installed one to the package's version), `stock` uninstalls it and goes back to Android's own; `auto` is the same as `stock` for now. Takes effect on the next cold boot. See [Package installer](instances.md#package-installer-next-engine). |
| `--frame-generation`, `--frame-multiplier` | Test, Next on Windows only: frame generation and its multiplier (2–6, default 2). Takes effect when the window is reopened and needs the matching [component](#components). See [frame generation and super resolution](manager.md#frame-generation-and-super-resolution-test). |
| `--super-resolution` | Test, Next on Windows only: enlarges the picture in the window to the chosen resolution. Takes effect when the window is reopened. |
| `--device-profile` | Next device profile ID; `default` restores the system model. |
| `--soc-manufacturer`, `--soc-model`, `--gl-vendor`, `--gl-renderer` | SoC manufacturer and model, OpenGL ES vendor and renderer on Windows and [Linux](linux.md#device-profiles-and-arm64-translation) Next. Requires a Google Play image with KernelSU. Omit to keep, pass an empty string to clear. Cold boot to apply. |

`modavd --json device-options 2` lists profiles, availability and suggested names for instance 2. Example: `modavd set 2 --device-profile oneplus-15 --soc-manufacturer QTI --soc-model SM8850 --gl-vendor Qualcomm --gl-renderer "Adreno (TM) 840"`. Use `modavd set 2 --gl-renderer=` to clear just the renderer name.

### `clone` and `delete`

| Command | Syntax | Description & limits |
| --- | --- | --- |
| `clone` | `modavd clone <i> [--title T] [--shared] [--storage-dir DIR]` | Copy a stopped Android 17 instance to a free index and ports. The default is a full copy. Copying stops if deletion is in progress or required disk files are missing. `--shared` keeps private writes over a read-only disk and cannot be combined with the Windows `--storage-dir` option. Android 14 does not support cloning. |
| `export` | `modavd export <i> <file.modavd>` | Export a stopped instance (Windows bundled Next engine, Android 17 Google Play x86_64). The archive contains games, guest data and basic instance settings; it may contain login sessions, so keep it private. An existing file is never overwritten. |
| `import` | `modavd import <file.modavd> [--title T]` | Import a trusted archive as a new instance. The target root needs the same original system image on the same drive as its instance directory. Import preserves the data disk encryption setting. Preset sizes use archive version 1 for encrypted disks and version 2 for unencrypted disks. Custom sizes require version 3 to preserve both dimensions. Older managers reject that version. The restored instance takes a new index, remains shut down and never replaces an existing instance. Without `--title`, the manager adds a number if the name is already in use. An unnamed instance gets its new default name. The archive preserves guest data and basic hardware settings, not host paths, proxies, hotkeys or external bindings. Instances with a separate SD card cannot be archived yet. The archive skips holes and does not duplicate inherited disk data; restore and export of compressed instance disks need extra space for temporary disks. In the manager, use Import instance at the top and Export instance under More in the source instance's settings. |
| `delete` | `modavd delete <i> [<j> …] --yes` | Permanently deletes stopped instances and their data disks. If deletion stops partway through on Windows, close any programs using the files or folder. Check the index and path and make sure you can delete all remaining files before retrying. Batch mode skips running or busy instances and exits with the first failure code. |
| `forget-storage` | `modavd forget-storage <i> --yes` | Windows only. For a registered external instance whose storage is unavailable, remove the local registration and release the index. External data stays intact. Restoring the path later will not restore the registration. |

Some Windows volumes preserve holes in files but cannot list the allocated ranges. Copying a sparse disk can then require reading the entire file. If the destination cannot preserve holes, the manager rechecks free space against the full file length.

### Shared data disks

Shut down the instance and choose **Share a read-only data disk** when copying, or run `modavd clone 8 --shared`. Both instances use a read-only base in `avd/.modavd-shared` and keep their changes in separate writable layers. The new index has its own ports. Apps, sign-ins and device identifiers are copied. Avoid using the same account on both devices at once. Only share instances belonging to the same user in the default instance directory.

| Command while stopped | Purpose |
| --- | --- |
| `modavd disk 8 shared` | Show the object ID and allocations for the private layer, read-only base and index. Count each shared object once across all instances. |
| `modavd disk 8 share` | Merge an existing disk by content. Run on one instance, then on other instances of the same capacity. For a shared base this builds its missing index once. |
| `modavd disk 8 verify-shared` | Read the base and verify its index and SHA-256. If a fast copy has no index yet, the first run records a baseline. Run again to compare. |
| `modavd disk 8 detach` | Restore an independent disk with all current changes. Detach before resizing, compacting, moving or exporting one instance, or using an older manager. |

**Game updates and accounts**

- Install the game and download its assets before copying. If possible, make the copy before signing in and use a different account on each instance. Copies inherit existing credentials. Signing out changes only that instance’s local files, but the game server may revoke sessions on other copies too.
- Update each instance separately. Each writes patches to its own layer, and uninstalling the game leaves the read-only base intact. After major updates, the total may exceed the space used by full copies. Running `share` again on a shared disk only fills in a missing index. Running `clone --shared` again copies the current writable layer and reuses the same base.
- To share updated assets among new copies, make a backup first. Allow room for a full disk and a free instance slot. Update the game on your template (instance 8), shut it down, then run `modavd disk 8 detach` followed by `modavd clone 8 --shared`. Existing copies keep the old base. Before deleting any, check that the new copy can start the game, sign in and recover your progress. Deleting a copy removes its sign-in state and local data. Its unique saves do not transfer automatically.

**Space and backups**

- Automatic growth pauses while sharing. Leave 2 GiB free in addition to space for the copy and temporary files. Initial conversion, fallback when fast copying is unavailable and detaching can require temporary space for a full disk. Indexing and verifying compressed images may require temporary space to expand the data. Detaching or making a full copy accounts for the disk blocks that may be written after decompression. On Windows, detaching or making a full copy of a shared instance needs a temporary copy of the local raw disk if an identical read-only seed is unavailable. Snapshots and unsupported backing chains prevent conversion. Merging independent disks shares identical 64 KiB logical blocks at matching offsets. Linux and macOS also use copy-on-write where available, so actual disk growth may be smaller than the combined file allocations.
- Shut down all instances and back up the entire `avd` folder and `mas-avd.json` together. Preserve the hidden `avd/.modavd-shared` folder, each instance’s `.modavd-shared.ref` file, timestamps and permissions. Leave the base in place. Deleting one instance in the manager drops its own reference. The manager reclaims the base only after confirming the last reference is gone.
- Before backing up, run `modavd disk 8 verify-shared` for each shared disk. Replace 8 with the index of an instance using that disk. If it creates an index, run it again to compare the data. Creating the first index cannot detect earlier changes.
- Choose a tool and destination that preserve modification time precision, read-only attributes and sparse regions. Linux tests passed with `cp -a` and GNU tar using `--format=pax --sparse`. Plain tar or ZIP may lose timestamp precision or read-only attributes.
- After restoring, keep all instances off and run `verify-shared` again. An empty staging folder left after publishing the index does not block verification. If only timestamps or read-only attributes changed, the manager compares the data with the original index before recording the new timestamps and restoring read-only access. If attributes changed and no index exists, make a fresh backup from the intact original and restore the whole set. Verification cannot repair damaged data. If the content differs, restore the whole set from a single known-good backup.

**After an interrupted copy or detach**

- Keep the instance off and run `modavd disk 8 shared` with the current manager. It checks the pending operation record and the actual disk header to roll back or complete the switch. Compaction is blocked until the switch is resolved. If the checks fail, keep the entire directory, including hidden files, and check the disk and backups. Leave markers, permissions and base images intact.
- The source switches to a shared disk before the manager registers the copy. If registration fails, the source may still be shared. Run `modavd disk 8 detach` if needed. An unregistered `.avd` folder may still contain data and shared disk references. Check its index and confirm it belongs to an unfinished copy you no longer need before using `modavd delete <i> --yes` to remove it.

**Test coverage**

- [Native Windows 11 / NTFS tests](https://github.com/ModAVD/ModAVDManager/pull/834#issuecomment-8273057428) used preview build `1d4a4d1b`, the bundled `qemu-img` 2.12.0 and Android 17 Next Google Play x86_64. Shared cloning, index verification, starting two instances together, write isolation, persistence after reboot and moving the whole bundle all passed. Both instances booted after a forced interruption of `detach`, and retrying succeeded. The tests also confirmed that the base was reclaimed after the last reference was removed and that deletion could be retried from the CLI once the folder was no longer in use.
- The experimental Linux x64 08 build was tested for game startup without signing in and for write isolation. A Linux test using `qemu-img` and temporary images deleted the original first, compared the copy before and after detaching it, and confirmed that removing the last reference freed the base disk.
- Tests of the Windows build under Wine covered synthetic disk operations and resuming deletion after releasing a lock on the folder, the registration file or the instance list.
- [Follow-up Windows 11 / NTFS tests](https://github.com/ModAVD/ModAVDManager/pull/834#issuecomment-8279547054) on `a92e1a32` confirmed that a copy ran after deleting the source. Data comparisons and retries passed after forced interruptions of `clone --shared`, `detach` and `share`. That build also reproduced NTFS reservations exhausting free space when detaching a 256 GB disk.
- The read-only backing change still needs a native Windows test of NTFS reservations with a 256 GB disk. Windows ReFS, the deletion retry UI, full and shared copies on macOS APFS, power loss, real game upgrades and simultaneous sign-ins with different accounts also remain untested.

## Starting, stopping and launching apps

> [!NOTE]
> There is no `restart` command. Run `stop`, then `start`.
>
> macOS defaults to headless operation. `--window` and `window` require a [bound](macos.md#standalone-window), signature-verified NextDisplay app. `stop --force` is not available on macOS.

### `start`

**Purpose**: Start an instance, wait for Android boot and post-boot setup, and verify `/sdcard` is writable before returning (up to 60 s wait; warns on timeout).

**Syntax**:

```text
modavd start <i> [--window | --headless] [--timeout 300] [--no-bridge] [--launch PKG[/ACTIVITY]] [--wait]
```

| Option | Default & notes |
| --- | --- |
| `--window` / `--headless` | Cold boots default to headless. Omitting both adopts a running instance as-is. Switching windowed→headless (or Classic headless→windowed) returns `busy` (exit `5`). Next can attach a window to a running headless instance with `--window`. |
| `--timeout seconds` | Boot wait limit, default `300`. Timeout or Ctrl+C only stops waiting; rerun `start` to adopt and finish setup. |
| `--no-bridge` | Skips automatic execution bridge installation for this run only. |
| `--launch target` | Opens a package or `package/Activity` (letters, digits, underscores and dots only; no `$` inner classes) and waits up to 30 s for foreground. |
| `--wait` | Requires both `--window` and `--launch`, otherwise exits `2`; unsupported game-session environments (including Windows) exit `4` before booting. |

**Notes on behavior and exit codes**:

- If the instance is shutting down, `start` waits up to `30` seconds before booting.
- When Classic installs or updates the bridge, preparatory cold boots run headless even if `--window` is passed.
- An app launch failure under `--launch` leaves the instance running with JSON `ok: true`, reports details in `data.app` (`state`: `launched` / `resumed` / `already-running`), and exits `3` (`app_not_installed`), `6` (`timeout`) or `7` (`app_launch_failed`).

**Examples**:

```powershell
modavd start 0 --window
modavd start 0 --headless --launch com.hypergryph.arknights
```

#### Windowed game sessions

On Linux x64 with X11 or XWayland, and on Apple Silicon macOS with a bound NextDisplay, using both `--window` and `--launch` also checks the window and reports its game session. Windows and headless app launching keep their existing behavior.

The old spelling `modavd play <i> <PKG[/ACTIVITY]> [--timeout seconds] [--wait]` remains a compatible alias for `start <i> --window --launch <PKG[/ACTIVITY]>`.

- **Window**: Boots the instance if it is off, or opens or reuses the window of a running one. If the emulator window cannot be confirmed, the app is not opened; the command reports `launch_failed` (exit `7`), and an instance that was just booted keeps running.
  - Linux x64 needs Fishtank and X11 or XWayland. See the [Linux x64 guide](linux.md#instance-windows-and-graphics).
  - On macOS, [bind NextDisplay](macos.md#standalone-window) first.
- **Launch result**: Once the app is in the foreground, waits up to 5 seconds for the game window to be drawn. The result is in `data.game.window`: `drawn`, `timeout` or `unavailable`. With `drawn`, the game may still be loading.
- **`--wait`**: The game counts as exited after 12 continuous seconds out of the foreground with its main process gone. A login screen keeps the wait active while the main process runs. Ctrl+C only stops watching; the game and emulator keep running.
- **End reason**: `data.game.end` is `exited`, `stopped`, `rebooted`, `disconnected` or `canceled`. The exit code is `7` if the emulator exits or reboots during launch, `6` if the connection is lost and `8` if canceled. If the app fails to open, the exit code is the one described for `--launch` above.
- Starting another game on the same instance before the first command has opened its game returns `busy` (exit `5`).

```sh
./modavd start 3 --window --launch com.example.game/.Main --wait
```

### `launch`

**Purpose**: Open an app on an **already running** instance without **ever** booting it.

**Syntax**: `modavd launch <i> <PKG[/ACTIVITY]>`

- Offline instances return `unsupported` (exit `4`); starting/stopping instances return `busy` (exit `5`).
- JSON `data` is `{instance, app}` with the same `app` fields and exit codes (`3` / `6` / `7`) as `start --launch`.

### `stop`

**Purpose**: Shut down safely. Sends HOME and waits 2 s if an app is foreground, then syncs and performs a clean Android shutdown, falling back to sync + kill. Google Play instances on the Windows new engine can do this without adb (see [`next_control`](advanced.md)).

**Syntax**:

```text
modavd stop <i> [--force] [--cancel-create]
modavd stop --all [--force]
```

| Option | Description |
| --- | --- |
| `--force` | Skips clean Android shutdown and runs sync + force kill (Linux requires `pidfd_open` / `pidfd_send_signal`). |
| `--cancel-create` | Allows interrupting a creating instance (refused by default even with `--force`). |
| `--all` | Stops all running and creating instances (marking `interrupted_create: true`). Envelope stays `ok: true` with `results` and `failed`; exits with the first failure code. |

`adb_state` reports the instance's private ADB state prior to shutdown (`device`, `registered`, `recovered`, `offline`, `unknown`, `not_found`, `server_down`). `system_crashed: true` means that Android's system process crashed during the shutdown: the data disk was closed properly, but what the system saves last may be incomplete.

## Apps and guest tools

### Core interaction

| Command | Syntax | Description |
| --- | --- | --- |
| `window` | `modavd window <i> show\|hide\|detach` | Shows or hides the window of a windowed instance (Classic headless has none; Next starts the window program on `show`). `detach` closes the window of a Next instance, which keeps running headless. Linux has no `hide` and needs X11 or XWayland for the window. |
| `install` | `modavd install <i> <apk> [--new-package package]` | Runs `adb install -r` by default, allowing updates. Timeout is `900` seconds. For a first install only, pass `--new-package com.example.game`. The manager checks the APK package name and asks Android to enforce the name and refuse replacement with `-R --pkg`. For a first install, choose a trusted single APK directly. A symlink to the file is rejected. A matching package name does not identify the publisher. An explicit package mismatch in the host manifest check or Android installer sets `error.details.reason` to `package_mismatch`. An existing app yields `package_already_installed`. |
| `shell` | `modavd shell <i> [--timeout seconds] <cmd...>` | Runs a guest command over private ADB. Prefix commands starting with `-` using `--`. Without `--json`, returns the guest exit code. |
| `adb` | `modavd adb <i> [--] <adb args...>` | Passthrough to `adb -P <private> -s <serial>` with raw stdio and exit code (no JSON envelope). |

### Proxy, bridge, Store, KernelSU and region

| Command | Syntax | Platform / engine & notes |
| --- | --- | --- |
| `proxy` | `modavd proxy <i> [on\|off\|test] [--server URL\|auto \| --clear] [--add P] [--remove P] [--apps P]` | Windows only: per-app proxy; see [Per-app proxy](instances.md#per-app-proxy). `test` exits `9` if unreachable. |
| `bridge` | `modavd bridge <i> install\|uninstall\|verify\|restore\|keep-current\|recover-installer\|keep-stock-installer` | Windows only. Classic manages execution bridge and installer recovery; Next (with dual libs and KernelSU) supports `install\|uninstall\|verify\|restore`. See [arm64 execution bridge](instances.md#arm64-execution-bridge). |
| `playstore` | `modavd playstore <i> install\|uninstall\|status\|gsfid` | Next has built-in Play Store (`status` returns `built-in` even when stopped; install/uninstall unsupported). Linux and macOS support `status` only. See [Google Play Store](maintenance.md#google-play-store). |
| `gles32` | `modavd gles32 <i> on\|off\|status` | Classic with bridge only: experimentally reports GLES 3.2. See [Reporting GLES 3.2](instances.md#reporting-gles-32). |
| `ksu` | `modavd ksu <i> install\|uninstall [--purge --yes]\|status\|modules\|module install <zip>… [--no-reboot]\|module remove <id> [--no-reboot]` | Windows Classic (API 34) only. See [KernelSU](maintenance.md#kernelsu-experimental). |
| `app-root` | `modavd app-root <i> on\|off\|auto\|status` | Windows Next only: controls root access for apps (`auto` currently equals `off`). See [App Root](instances.md#app-root-next-engine). |
| `regional` | `modavd regional <i>` | Windows only: separates configured, host and live guest language/time zone. |

### Keymaps (`keymap`)

```text
modavd keymap version
modavd keymap validate [--exchange]
modavd keymap capabilities <i>
modavd keymap get <i>
modavd keymap recordings <i>
modavd keymap save-recordings <i> --expect-revision N
modavd keymap save <i> --expect-revision N
modavd keymap import <i> --expect-revision N [--vendor mumu|ldplayer ...] [--allow-partial]
modavd keymap replace <i> --expect-revision N --profile ID
modavd keymap undo-replace <i> --expect-revision N
modavd keymap export <i> [--profile ID]
modavd keymap sources [--vendor ID [--source-install ID [--source-index N]]]
modavd keymap preview-import [<i>] --vendor ID [--width W --height H] --rotation R [--keyboard-layout us-qwerty]
```

Commands return UTF-8 JSON. `save`, `save-recordings`, native `import` and `replace` read JSON from standard input. Writes require `--expect-revision` to prevent concurrent overwrites. For `save-recordings`, keep the revision returned by `recordings` in the JSON and pass it as `--expect-revision`. Vendor imports also accept `--source-install`, `--source-index`, `--source-file`, `--source-hash`, `--candidate-hash` and `--allow-partial`. See the [keymap specification](../protocols/keymap.en.md) for sample exchange files, native macros and upgrade steps.

### Game import

| Command | Syntax | Description |
| --- | --- | --- |
| `game-sources` | `modavd game-sources [--target N]` | Lists local `mumu` and `ldplayer` instances; adding a Next target `--target N` also lists local Classic `modavd` instances. |
| `game-apps` | `modavd game-apps <mumu\|ldplayer\|modavd> <source> [--target N]` | Starts the source if needed and lists third-party apps. |
| `game-files` | `modavd game-files <mumu\|ldplayer\|modavd> <source> <package> [path] [--target N]` | Lists public resource files for a game. |
| `import-game` | `modavd import-game <mumu\|ldplayer\|modavd> <source> <target> <package> [--data PATH] [--overwrite]` | Copies APK, OBB and selected resources to a running target. `--data` applies only to `mumu`/`ldplayer` (repeatable); `modavd` transfers whole directories. See [Importing games](manager.md#importing-games). |

## Disk management

> [!NOTE]
> `disk info` works on every platform. `trim`, `compact` and `reclaim` are for Windows instances; Apple Silicon macOS and Linux x64 do not offer them.

| Command | Syntax | Description |
| --- | --- | --- |
| `disk info` | `modavd disk <i> info` | Shows logical size and host usage. A read-only qcow2 check reports the writable layer’s allocation only when stopped and locked. It estimates reclaimable space on independent disks and omits `reclaimable_bytes` on shared disks. It never repairs images. |
| `disk trim` | `modavd disk <i> trim` | Issues `FITRIM` on a running instance. **Success only means the request returned**, not that guest maintenance finished. Exits `4` if unsupported by emulator. |
| `disk compact` | `modavd disk <i> compact` | Compacts a stopped, snapshot-free data disk. Skips rewriting when savings are too small; verifies before atomic swap. Supports Windows NTFS/ReFS. See [docs/protocols/COMPACT.md](../protocols/COMPACT.md). |
| `disk reclaim` | `modavd disk <i> reclaim [--yes]` | Trims and compacts in one step. Stopped instances boot headless, trim, compact and stay off. Running instances require `--yes` to shut down and restart in their original mode. Without root, only compaction runs. |

If ModAVD cannot confirm that both the original and its copy stayed unchanged during compaction, it stops the replacement and writes a `.cmp.keep` marker in the instance folder. While the marker exists, ModAVD keeps the `.cmp` copy for inspection and blocks startup, cloning and export.

Instance archives omit this copy. Back up the entire instance folder and any backing images it references. Keep both disks and verify the data before moving the marker out of the folder. If you are unsure, keep the instance off and contact the maintainers. Do not overwrite the original with the copy.

## Checks and diagnostics

| Command | Syntax | Platform & notes |
| --- | --- | --- |
| `check` | `modavd check [--memory M]` | Pre-boot checks (path, components, emulator build, acceleration, Vulkan, disk). Adds a non-blocking `clock` warning when Windows runs with `useplatformclock`. Memory is not checked (`--memory` kept for compatibility). Exits `0` even when not ready—check `ready`. Linux marks Vulkan untested (non-blocking). |
| `report-config` | `modavd report-config [--no-clipboard]` | Read-only system specs and installed games from running instances, copied to clipboard. Windows, Linux x64 and Apple Silicon macOS (copying on Linux needs `wl-copy` or `xclip`). |
| `collect-info` | `modavd collect-info [--instance N]… [--out-dir D] [--stage-dir D] [--keep-stage] [--no-explorer] [--bugreport]` | Read-only diagnostic zip bundle. Windows, Linux x64 and Apple Silicon macOS (`--bugreport` is Windows-only). |

**`collect-info` platform scope**:

- **Windows**: Defaults to the Desktop and highlights the zip in Explorer. Collects emulator, manager, boot-watch and private ADB logs (last 5 MB each), `%TEMP%\adb.log` (last 2 MB), `netsh` reserved TCP ports, and last 3 days of dropbox crashes/ANRs per running instance (no root; up to 40 entries, 2 MB, 30 s). `--bugreport` adds full system bugreports (slow, up to 5 min each). See [Diagnostic mode](manager.md#diagnostic-mode) for extended retention and budgets. `summary.txt` also lists the Windows boot options about clocks and virtualization, why a guest left its normal clock source, and the latest CPU use inside Android per instance (from its newest logcat). If `useplatformclock` is on, it gives the command that turns it off. The DNS section lists each DNS server, its network adapter and whether it works. The graphics memory section lists dedicated and shared memory with current use for each graphics card, and how much memory the driver lets a Vulkan program allocate.
  - If a window closes while the instance keeps running, check `logs/mas_<N>-window.log` in the ZIP. The bundle includes up to the last 256 KiB of the current window log for each selected instance. Rotated logs are excluded. These logs may contain local paths and output from earlier launches. Before sharing the bundle, read each included window log in full. If a log contains private information, remove it from the ZIP.
  - When a collected emulator log explicitly reports a Vulkan host or device memory allocation failure or device loss, `summary.txt` lists each Vulkan error name once per file. An error may occur without appearing in the summary. These entries do not indicate how often an error occurred or why the emulator exited.
- **Apple Silicon macOS**: Collects hardware, macOS, HVF, Metal and component versions, allowlisted instance settings and up to 8 emulator logs (≤ 2 MiB each, ≤ 20 MiB total text), filtering credentials, paths and device IDs. Omits screenshots, system dumps and other apps' logs.
- **Linux x64**: Same scope, limits and filtering as macOS. The hardware part has the distribution, kernel, CPU, memory, whether KVM can be used, graphics card IDs and drivers, and the desktop session type. Saved to the desktop folder, or to the home folder when there is none; the folder opens when `xdg-open` is available.
- Canceling with Ctrl+C removes the unfinished zip and staging folder (unless `--keep-stage` is given).

## Components and updates

### `components`

```text
modavd components [status [--engine classic|next]]
modavd components source [auto|googledownloads_cn|tencent|google]
modavd components fetch [--engine next] [--accept-license]
                        [--mirror ID] [--mirror-url URL] [--keep-downloads]
                        [--connect-timeout S] [--stall-timeout S] [--manifest-timeout S]
modavd components fetch --kernelsu
modavd components fetch --frame-generation fsr|xess|dlss [--accept-license]
modavd components import-playstore <file or folder>…
modavd components import-ksu <file or folder>… [--lkm-sha256 SHA256]
modavd components prune-legacy [--yes]
```

- **Google components**: On Windows and native Apple Silicon macOS builds, use `fetch` or `fetch --engine next` for adb and the Android 17 Google Play image. Linux offers `components status` only; [prepare the SDK manually](linux.md#preparing-the-root-folder-and-sdk). `import-playstore`, `import-ksu` and `prune-legacy` are Windows-only.
- **KernelSU fetch (`fetch --kernelsu`)**: Applies only to **Windows x64 Android 14 (API 34) Classic**. It **must be used alone** and cannot be combined with `--engine`, `--accept-license`, `--mirror`, `--mirror-url`, `--keep-downloads`, `--play-store` or any other `fetch` option (doing so returns `usage`, exit code `2`). KernelSU for the Android 17 (API 37) Next engine ships with the full ModAVD package and is not downloaded with this command.
- **Frame generation fetch (`fetch --frame-generation`)**: a test for Next on Windows. It also **must be used alone**. The files come from the official GitHub releases of AMD, Intel or NVIDIA, are checked against pinned sizes and SHA-256, and go to `sdk\framegen`, which ModAVD updates keep. The vendor's license terms are shown first, and only `y` continues. The one option that can be added is `--accept-license`, which confirms you have read and accepted the terms. With `--json`, omitting `--accept-license` returns `usage` (exit code `2`) before any network request. The terms are kept with the files. Interrupted downloads of the same pinned vendor files can resume after restarting ModAVD; the next attempt still requires accepting the current terms.

See [Fetching the Google components](maintenance.md#fetching-the-google-components), [Google Play Store](maintenance.md#google-play-store) and [KernelSU](maintenance.md#kernelsu-experimental).

### `update`

```text
modavd update [status|check|prepare|install|recover]
              [--source github|mirrorchyan] [--channel stable|beta] [--cdk-dpapi BASE64] [--automas-version V]
              [--package ZIP --sha256 HEX]
```

`--package` and `--sha256` are only for the macOS [local update package](../macos/MACOS.en.md). `--after-pid`, `--reopen`, `--reopen-arg` and `--handoff-id` are internal flags used by the manager handoff for `install`. Linux has only `status`, `check` and `--channel`; installing is done [in the manager](maintenance.md#linux-full-package). See [Updating ModAVD](maintenance.md#updating-modavd).

## Machine-readable output and contracts

### `--json` envelope and log stream

- **stdout**: Exactly one line of JSON:
  - Success: `{"ok":true,"data":…}`
  - Failure: `{"ok":false,"error":{"code","message","advice","details","output"}}` (`advice`, `details`, `output` and `data` omitted when empty)
- **stderr**: NDJSON logs, one `{"time","level","msg"}` object per line (commands such as `update` and `import-game` add a `progress` field). Callers must tolerate unknown keys and must not merge stderr into stdout.
- **Protocol version**: `protocol` in `modavd version --json` is `2` (incremented only on breaking changes or removals).
- **Port fields**: Read `port_base` from `list`/`check` and `serial`, `adb_address`, `ports` from `status`/`info`/`list` rather than computing `20000 + 10 × i`.

`error.output` contains raw logs or command output as a string. Human-readable output shows it in a separate Details section.

### Common `error.details` keys

`details` is an optional string map (`map[string]string`), shared by CLI `--json`, manager HTTP responses and MCP `isError` text (appended as `error.details: {…}`).

| Key | Common values and meaning |
| --- | --- |
| `reason` | Refines `busy`: `running`, `locked`, `starting`, `stopping`, `window_mismatch`, `port_in_use`, `port_other_root`. Refines `start`/`create` failures: `hypervisor_access_denied` (WHPX `hr=80070005`, often anti-cheat or security software), `graphics_driver_too_old` (the graphics driver is below the engine's minimum; comes with `graphics_card`, `driver_current` and `driver_required`), `graphics_card_too_old` (even the latest driver of the card is below it), `adb_unavailable` (Android has booted and runs, only adb does not reach it; the code is `timeout`, and a failed `start` leaves the instance running). Also `installer_unsafe`, `gles32_no_bridge`, `no_bridge`, `playstore_files_missing`, `no_gsf_id`, `unknown_file`, `mismatch`, `incomplete`. |
| `lock` | Lock category when `reason=locked`: `start`, `stop`, `boot`, `bridge`, `create`, `guest`, `disk`, `metadata`, `config`. |
| `instance_status` / `qemu_running` | Snapshot recorded on `start` or `create` failure (`qemu_running`: `"true"` / `"false"` / `"unknown"`). |
| `instance_exists` | Whether files or metadata occupy the index after a failed `create` (they may come from another creation; do not delete them on this basis). |
| `boot_diag_dir` | Directory holding failed-boot guest diagnostics (`logs\mas_<i>-<time>-bootfail\`, newest 3 kept, 30 s budget). |
| `overlay_backup_dir` | Backup directory created during offline package-installer recovery. |

### Startup status (`online`)

- `status` transitions to `online` only after Android boots **and** post-boot setup (patches, tuning, IME, first-boot setup, `/sdcard` write check) completes. Meanwhile `status` stays `starting`, reporting `setup_step` (`boot`, `vulkan_fix`, `tune`, `ime`, `first_boot`, `sdcard`, `bridge`, `bridge-restart`) and `setup_progress` (`0–100`).
- Post-boot waiting caps at `60` s: afterward `status` becomes `online` while setup continues, with `setup_unfinished` naming the pending step.
- Emulators started outside `modavd` (or whose `start` exited early) become `online` as soon as Android finishes booting.
- `adb_unavailable: true` means Android is running but adb does not reach it; `status` is still `online`. The screen is still shown, and the enlarged preview of the manager and phone access still take touches, but commands that go through adb, such as `shell`, `install` and `launch`, fail. The rotation of the screen is read through adb, so the picture stays as it was turned before: after an app turns the screen it may lie on its side, but touches still land where you see them. Older instance windows take no touches meanwhile. Only Google Play instances on the Windows new engine with unencrypted data and [`next_control`](advanced.md) on report it, and the field is absent while adb works. When such an instance is started and Android comes up but adb never connects, `start` ends with `timeout` after about `30` seconds (`error.details.reason` is `adb_unavailable`) and the instance keeps running. If it has a per-app proxy that could not be confirmed yet, `setup_unfinished` is `tune`.
- During `bridge-restart`, `stop` (including `--force`) from another caller returns `busy` (`reason: starting`).
- Windows windowed starts display a progress overlay (`__bootoverlay`) until `online` or the 60 s cap, then restore window input cleanly.

### Creation progress

- During `create`, both `status` and `busy` equal `creating`, and `creation_progress` tracks `0–100` by completed steps. Normal `start`/`set`/`delete`/`stop` fail with `busy` (exit `5`); cancel via `stop <i> --cancel-create`.
- Failures or cancellations leave `status: "create_failed"` with `creation_error` and `creation_log`; retry with `create --resume N` or delete with `delete N --yes`.
- `creation` values: `""`, `creating`, `failed`.

## Exit codes and error codes

### Exit codes

| Code | Meaning | Common `error.code` values |
| --- | --- | --- |
| `0` | Success | — |
| `1` | Internal error | `internal`, `metadata_unreadable`, `not_implemented` |
| `2` | Bad usage/arguments or license declined | `usage`, `invalid_argument`, `license_declined` |
| `3` | Instance not found or app not installed | `not_found`, `app_not_installed` |
| `4` | Root not ready, check failed, or unsupported | `not_ready`, `precheck_failed`, `unsupported` |
| `5` | Busy, already exists, or port conflict | `busy`, `already_exists`, `port_conflict` |
| `6` | Timeout | `timeout` |
| `7` | Start or app launch failed | `launch_failed`, `app_launch_failed` |
| `8` | Canceled (Ctrl+C or MCP cancel) | `canceled` |
| `9` | Download/update unavailable or rejected, or proxy unreachable | `update_unavailable`, `update_rejected`, `components_unavailable`, `components_rejected`, `proxy_unavailable` |
| `10` | Insufficient host memory | `insufficient_memory` |

**Special exit code rules**:

- `shell` without `--json` returns the guest command's exit code.
- `adb` returns `adb`'s own exit code.
- `start --launch` and `launch` keep JSON `ok: true` on app-launch failures while exiting `3`, `6` or `7`.
- `bridge`, `playstore` and `gles32` without `--json` exit `1` if the resulting state does not match the request.
- `stop --all` and batch `create` / `delete` return the first failure's exit code on partial failure.
