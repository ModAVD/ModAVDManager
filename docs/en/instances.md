# Instance settings

[简体中文](../zh/instances.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

Configure common instance options in the graphical manager or via [`create` and `set`](cli.md#instance-lifecycle). For manual switches in `modavd.toml`, see [Advanced settings](advanced.md#modavdtoml).

## Resolution and DPI

New instances default to `1080p`. Choose a preset or enter a custom width and height.

| Preset | Dimensions | Default DPI | Notes |
| --- | --- | --- | --- |
| `1080` | `1920×1080` | `280` | Default for new instances |
| `720` | `1280×720` | `240` | Lower resource usage |

Choose **Custom** under Resolution when creating an instance or editing its settings. For the CLI, run `modavd create --resolution 1600x900` or `modavd set 0 --resolution 1600x900`. Both dimensions must be even integers from 160 to 4096 inclusive, with width ≥ height. Use the orientation setting for portrait. Automatic DPI is 240 for a short edge up to 720 pixels and 280 otherwise.

A change takes effect on the next cold boot. Setting only DPI or orientation preserves the dimensions. A valid existing size is kept, including a tall legacy canvas. Missing or invalid legacy dimensions fall back to 720p. To revert before using an older manager, run `modavd set 0 --resolution 1080 --dpi auto`.

- A custom size is kept in the instance's [`modavd.toml`](advanced.md#modavdtoml) (`resolution` under `[emulator]`), which you can also edit directly. Before each boot, the manager writes the size to `config.ini`, which the emulator reads, without runtime `wm size` or `wm density` overrides.
- **DPI options**: Choose `160`, `240`, `280`, `320`, `400`, `480`, or `--dpi auto` (follows the resolution). Changing the preset in the manager resets DPI to that preset's default, and going from a preset to a custom size makes DPI automatic unless you had picked another value; CLI `--dpi` and MCP `dpi` preserve the current DPI when only the resolution changes.
- **Orientation**: Defaults to `landscape`. With `--orientation portrait`, the canvas remains wide, `hw.initialOrientation` in `config.ini` is set to `portrait`, and Android rotates after boot. Automation tools such as MAA require landscape.
- **AUTO-MAS compatibility**: AUTO-MAS prefers the packaged CLI, which preserves the chosen preset. Older roots without a usable CLI fall back to the Python launch path fixed at `720p`.

## CPU, memory and frame rate

Available ranges depend on the engine (see [CLI: Engine resource limits](cli.md#engine-resource-limits)):

- **Classic**: Memory `3 / 4 / 5 / 6 / 8 GB`, CPU cores `2 / 4 / 6`, frame rate `15 / 30 / 60` (default `60`; `30` gives the most even pacing for 30 fps-capped games; `15` is for idling only). Other frame rates are rounded down to the nearest step (above 60 becomes 60).
- **Next (Android 17)**: Memory `1024–8192 MB` (any integer), CPU cores `1–6`, refresh-rate presets `15 / 30 / 60 / 75 / 90 / 100 / 120 / 144 / 165 / 180 / 200 / 240 / 280 / 300 / 360 / 480 / 500 Hz` (defaults: `6` cores, `6144 MB`, `60 Hz`). Existing exact values in `1–1000 Hz` stay intact until changed. For frame-capped games, pick a multiple of the cap for smoother pacing.

### Single CCD affinity

On Windows and Linux x64 Next, open the instance performance settings on an AMD host with at least two complete shared L3 groups. Windows requires a single processor group. Linux supports online CPU IDs 0–1023. Up to 64 groups are supported. Group IDs follow the first logical processor of each cache and may differ from firmware or kernel cache IDs. Check them again after moving hosts.

- **Default policy** (`auto`) keeps boot scheduling. Linux uses the OS scheduler. On Windows hosts with unequal L3 sizes the manager may place the entire QEMU process on one group. Shut down the instance and start it again when switching to or from this policy.
- **Balanced** (`balanced`) places only this instance’s vCPU threads (WHPX on Windows, KVM on Linux). The manager subtracts their usage from the current group. It moves after another group is at least 15 percentage points less busy for three consecutive samples and the current placement has lasted at least 30 seconds. A larger cache wins initial ties.
- **Group ID** (e.g. `0`) confines only vCPUs to that L3 group, leaving rendering and audio threads alone. **Off** (`off`) lets the OS schedule them. Switching between these three explicit modes usually takes a few seconds. Only thread masks still under manager control are restored. External limits are respected.

If no candidate has room for the running vCPU count, the preference stays saved without forcing a binding. Fetch instance details or run `modavd info 4 --json` (replace 4 with the instance index). Check `ccd.active` and `ccd.workers` to verify placement. A saved choice alone does not confirm it. If the manager cannot verify every vCPU thread, lacks permission or detects an external change, check host restrictions and restart the instance if necessary. Restore the original policy with `modavd set 4 --ccd-affinity auto` followed by a cold boot.

## Instance storage location

When creating or cloning a Windows Next instance, enter the absolute path of an existing folder outside the bundle under **Instance storage location**, or pass `--storage-dir DIR` to `create` or `clone`. Use a regular folder on a fixed local NTFS or ReFS drive outside all ModAVD installations. The path must be free of symbolic links and junctions. Prefer ASCII paths because some versions of the disk tool cannot open paths containing Chinese characters. Leave it blank to keep using the bundle’s `avd` folder. A batch shares one parent folder. Each instance gets its own `mas_<index>.avd` subfolder. Automatic selection skips indexes whose names are already taken by a file or folder at the destination. Specifying an occupied index fails and leaves the existing data intact.

**The current Windows emulator window cannot use or edit key mappings for external instances.** Keep the default location if you need key mapping.

When opening the emulator window, the manager temporarily creates `mas_<index>.ini` beside the external `mas_<index>.avd` folder and removes it after the window starts. If the manager exits unexpectedly during launch, it checks the existing file the next time you open the window. It can reuse the file read-only if the contents match exactly, the file is a regular file without links, and no other process is writing to it. Existing files are preserved. If verification fails, the instance can still run headless. Check the file at the path in the error details.

The system check shows free space on the bundle’s default drive. If low space on that drive is the only blocker, you can still create or start an instance on another drive. The external drive must have at least 8 GiB available. Creation and startup also stop if ModAVD cannot check its free space.

For instances with automatic disk growth, the manager shows one low-space warning per drive. Dismissing a warning on one drive leaves warnings for other drives visible.

The program, system image and instance registration stay in the bundle. Keep the original paths of the bundle, instance and registration files. If a drive is temporarily disconnected, the index stays reserved. Reconnect it with the original drive letter. If you moved the bundle or opened it through a junction, open ModAVD at its original path.

**Older managers without external storage support do not show external instances. Ignore any prompts to clean up leftover files for those indexes.** Removing the registration can leave the instance unavailable even after you upgrade again.

If the drive failed or was reformatted and you no longer need the instance, select **Remove registration** on the unavailable instance and confirm, or run `modavd forget-storage <index> --yes`. This releases the index and leaves the external folder and its data untouched. **Reconnecting the drive later will not restore the registration.** The manager refuses the operation if the registration is damaged or the instance is in use.

Deleting an instance removes its own data folder, so back it up first. An interrupted deletion cannot restore files already removed.

- If you see **Deletion incomplete**, close any program or terminal using the folder. Choose **Continue deletion** or retry `modavd delete <index> --yes`.
- If the empty folder or its parent is already gone, choose **Remove registration** after checking that you no longer need it.
- If a clone was interrupted and the destination drive is still available, check the target index and run `modavd delete <target-index> --yes` to clean up the partial copy. If the drive is lost and only the local registration remains, you can choose **Remove registration** instead.

To move data to another drive, shut down the source and clone it to the new location. Check the copy before deciding whether to keep the original. The copy has a new index but shares device identifiers and login sessions with the source. Export omits the host storage path. Import creates a new instance in the bundle’s `avd` folder.

On Windows, the manager flushes pending writes to each sparse file before copying it. If the file is read-only, another program blocks access, or the flush fails, the copy stops. Keep the original instance and check file permissions and open handles before trying again.

## Data disk

Choose `--data-gb auto|N` when creating an instance. Growing an existing disk and offline compaction below apply to Windows. Growing preserves game data; shrinking is not supported.

| Mode | Virtual size | Host usage & warnings | Storage key |
| --- | --- | --- | --- |
| Automatic (`auto`, default) | `256 GB` from creation | Sparse image grows only with written data (about 1 GB extra filesystem overhead vs 64 GB). Warns in `status`, `info` and manager hover text when host free space drops below `20 GB`. | `dataDiskMode: "auto"` in `mas-avd.json` |
| Fixed size (`16–512 GB`) | As specified | Never grows automatically. Warns once per boot when guest free space is below `5 GB` or `10%`, suggesting resize commands. | `dataDiskMode: "manual"`, `disk.dataPartition.size` in `config.ini` |

- Older Classic instances without `dataDiskMode` default to `auto` and grow to 256 GB before their next boot. Some disks originally created at 16 GB or smaller stop around `30.375 GB` during online growth (not a universal cap); once detected, the manager stops retrying resize on every boot. Retry offline via `set <i> --data-gb N` or `set <i> --data-gb auto`.
- **Next engine on Windows (Android 17)**: Keep KernelSU enabled and shut down before changing size or mode. Expansion requires NTFS or ReFS and space for a temporary overlay; checks run both when saving and on next boot. If expansion fails while the original disk remains intact, the instance starts at its old size and reports the pending target and reason (you can lower the target back to the actual size without shrinking). Existing fixed-size disks stay fixed.
- **Apple Silicon macOS and Linux x64**: Next supports `disk info`, but not `compact`, `trim` or `reclaim`.

See [CLI: Disk management](cli.md#disk-management) for usage, trim and compaction.

## Sound

Set with `set <i> --sound always|window|off`, effective at the next boot (enabling a sound card adds some CPU overhead):

- `off`: No sound card. Instances created by older versions whose sound was never set also use this.
- `window` (default for new instances): Enabled only for windowed starts; headless starts (AUTO-MAS, scripts) omit the sound card.
- `always` (legacy alias `on`): Enabled for both windowed and headless starts.

Stored in `mas-avd.json` under `instances.<i>.sound` (legacy booleans `true`/`false` read as `always`/`off`).

## Background app keepalive

Configure via instance settings, CLI `--app-keepalive on|off`, or MCP `app_keepalive` (next boot):

- `off` (default): ModAVD stops third-party apps after `60` continuous seconds away from the foreground (returning cancels the timer). Launcher, active keyboard, system apps and Google services are exempt.
- `on`: Leaves background apps running.

Stored in `mas-avd.json` as `instances.<i>.appKeepalive` (defaults to `off` when absent).

## Per-app proxy

A guest-side root daemon (`modavd-proxyd`, embedded in the host binary) routes traffic for the listed package names through a proxy using UID policy routing and a transparent proxy. All other apps connect directly, and no VPN is exposed to apps or Android.

```powershell
modavd proxy 0                                   # inspect config and guest state
modavd proxy 0 on --server auto                  # enable using host proxy detection
modavd proxy 0 --add com.example.game            # add package
modavd proxy 0 --remove com.example.game         # remove package
modavd proxy 0 --apps com.a,com.b                # replace list ("" clears it)
modavd proxy 0 --clear                           # clear address and disable (keep list)
modavd proxy 0 off                               # disable (keep address and list)
modavd proxy 0 test                              # probe current proxy from host
```

- **Address format**: `socks5://IP:port` or `http://IP:port` (IPv4 and `localhost` only). `127.0.0.1` and `localhost` are stored as `10.0.2.2` for the guest; omitting the scheme probes the port from the host.
- **`auto` detection**: Checks `ALL_PROXY`, `HTTPS_PROXY`, `HTTP_PROXY`, then manual Windows "Internet Options" proxy settings (`socks=` preferred). The first `on` without an address uses `auto`.
- **Protocol behavior**: Mixed proxy ports (e.g. Clash `7890` / `7897`) are typically detected as SOCKS5 and carry TCP, UDP and DNS. HTTP proxies carry TCP and DNS only; UDP for listed apps will not work.
- **Fail-closed & DNS**: **When the proxy is unreachable, listed apps lose connectivity** rather than falling back to direct. DNS uses TCP to `1.1.1.1` through the proxy, and IPv6 is blocked for listed apps.
- **Limits & Google sign-in**: Up to `64` package names. For overseas games using Google sign-in, include `com.google.android.gms`.
- **When changes apply**: Immediate when running (`applied: "now"`), or at next boot through `modavd`, MCP or the manager (`applied: "next_boot"`). Guest reboots are restored by the boot guardian. Instances launched directly without `modavd` do not get proxy rules automatically.
- **Storage & diagnostics**: Saved under `instances.<i>.appProxy` in `mas-avd.json` (removed on instance deletion). `collect-info` grabs daemon state and the last 200 log lines for running configured instances. On PowerShell, prefer `--clear` to avoid dropped empty-string arguments.

## Language and time zone (Windows)

New instances copy the current Windows user's UI language and Windows time zone **once** during initial boot. Afterward Android manages both (changes inside Android settings persist across boots; time-zone persistence requires an emulator with the matching patch).

Neither option is shown in the GUI; use the CLI to specify or reapply them once on the next cold boot:

```powershell
modavd create --language host --timezone host
modavd set 0 --language en-US --timezone Asia/Shanghai
modavd set 0 --language host --timezone host
modavd regional 0 --json
```

| Flag | Values |
| --- | --- |
| `--language` | `host` (current host UI language), `preserve` (keep Android language and cancel pending request), or tags such as `zh-CN`, `en-US`. |
| `--timezone` | `host` (host time zone at next boot), `preserve` (pass no time zone; the emulator falls back to GMT on Windows), or an IANA zone (`UTC` maps to `Etc/UTC`). |

- **Legacy instances**: Instances without `instances.<i>.regional` are treated as already configured and keep their current time zone after upgrades. Changing time zones can affect game daily resets.
- **How mapping works**: Reads the stable key from `GetDynamicTimeZoneInformation` and maps it using [CLDR 49 world defaults](https://github.com/unicode-org/cldr/blob/release-49/common/supplemental/windowsZones.xml). Unknown host zones emit a warning and pass nothing; failing to read the host UI language on create or explicit `host` aborts before writing the instance.
- **Inspection**: `modavd regional <i>` separates configured values, last requested language, pending values and live guest values; offline/unreachable guests never masquerade config values as live observations.

## arm64 execution bridge

The execution bridge applies only to listed games (other apps use the default translation layer); see [`bridge_games` in `modavd.toml`](advanced.md#game-lists-and-guest-library-patches).

- **Classic engine (Windows)**: Installed automatically into the instance's system/vendor overlay (requires emulator 0.36+). Running `modavd bridge <i> uninstall` sets `instances.<i>.bridge` to `false` permanently; `start --no-bridge` skips only that run.
- **Next engine (Windows, Android 17)**: Google Play instances do not use the classic bridge. When dual libraries and KernelSU are available in the package, you can explicitly manage the module bridge offline via `modavd bridge <i> install|uninstall` (`verify` checks online, `restore` reverts to the stock translator entry).
- **macOS / Linux**: Not supported.

### Automatic install, updates and backups (Classic)

- Whenever `modavd`, MCP or the manager **starts** the emulator (not when adopting a running instance), it checks whether the bridge is missing or outdated. Installs/updates run after boot setup when no app is in the foreground and no APK install is active, performing cold restarts (usually 1 for updates, 1–2 for initial installs).
- Before checking an older instance or applying a new payload, the manager backs up the system overlays (deferring if disk space is low). If an install script aborts with uncertain state, the next normal boot restores the backup and retries once.
- **Moving a root folder**: Cold-start each bridged instance once at the original path with the updated manager or `modavd start`, then shut down and move the entire root including `modavd-bridge-backings.json`.
- **Status values**: `bridge` in `info`/`list`/`status` reports `off`, `pending`, `installed` or `unknown`; during install/update, `busy` is `bridging`.

### Recovery

- **Interrupted cold boot**: After files are installed, if a port conflict or WHPX access denial interrupts the cold boot, fix the issue and run `modavd start <i>` to verify the new version without reinstalling.
- **Restore previous overlays**: Shut down normally and open **Execution bridge** in the instance settings and click **Restore**, or run `modavd bridge <i> restore`. App data, Play Store and GLES settings are kept. Automatic updates pause for that payload until it changes.
- **Missing or corrupt backup**: Back up the instance yourself first. To keep the current overlays, shut down and run `modavd bridge <i> keep-current`. It boots windowed and clears recovery metadata only if the bridge matches a complete old or new version.

### Recovering the package installer

- When an error carries `error.details.reason=installer_unsafe`:
  - **Instance still running**: Leave it running and run `modavd bridge <i> recover-installer` for in-place recovery preserving the bridge and other overlay edits. For a failed creation, continue with `modavd create --resume <i>`.
  - **Guest rebooted or unreachable over ADB**: Run `modavd stop <i>`, then run `modavd bridge <i> recover-installer`. It moves `system.img.qcow2`, `vendor.img.qcow2` and `modavd-writable-system` into `modavd-installerx-backups` (keeping the data disk), boots stock to verify the installer, and shuts down.
- After recovery, review and reinstall the execution bridge, Play Store or GLES 3.2 as needed. Remove the backup directory once verified (deleting the instance also removes it).
- To keep the stock installer permanently on an existing instance, shut down, back up overlays, and run `modavd bridge <i> keep-stock-installer`.

## Reporting GLES 3.2

Experimental (Classic engine instances with the execution bridge):

- Some games declare GLES 3.2 in their manifest and are hidden by the Play Store when ModAVD reports `3.1`. Running `modavd gles32 <i> on` updates `ro.opengles.version` to `196610` (3.2) inside `/vendor/build.prop` in the writable overlay.
- **Limitation**: Only the reported version changes; rendering remains OpenGL ES `3.1`. Vulkan-based games work, while apps requiring real GLES 3.2 rendering install but fail to run.
- **Requirements**: Without the execution bridge it fails with `not_ready` (`reason: gles32_no_bridge`). You cannot run `bridge <i> uninstall` until `gles32 <i> off`. `on` / `off` perform one cold boot and verify the reported value.
- **Play Store cache**: Clear Google Play Store storage inside Android (**Settings → Apps → Google Play Store → Storage**; your account stays signed in) so the store re-evaluates compatibility.

Recorded as `instances.<i>.gles32`; in the manager, open **OpenGL ES version** in the instance settings to change it.

## App Root (Next engine)

Windows Next engine (Android 17 Google Play) loads KernelSU by default so `adb shell` has root, while keeping app root disabled.

- Manage via `modavd app-root <i> on|off|auto|status` (`auto` currently means `off`), or set `next_app_root = true|false` under `[guest]` in `modavd.toml`.
- `on` installs the official KernelSU Manager app so you can grant root per app; `off` removes the Manager, clears grants and restarts. While the instance is off, changes apply at the next boot.
- Or open **Root access for apps** in the instance settings of the manager; while the instance runs it also shows whether the KernelSU app is installed.

> [!WARNING]
> Apps granted root can read and write all instance data, and some games may detect the KernelSU Manager and refuse to run or penalize the account.

## Package installer (Next engine)

On Windows Next engine (Android 17 Google Play) instances, the screens for opening an APK or uninstalling an app come from the system's package installer. It can be Android's own or the bundled [InstallerX-Revived](https://github.com/wxxsfxyzm/InstallerX-Revived), which also installs XAPK, APKS and APKM files.

| Instance | Package installer |
| --- | --- |
| Newly created | InstallerX, from the first start on. Android's own when created with `create --stock-installer` |
| Existing before the ModAVD update, or imported | Android's own; switch it yourself if you want to |
| With KernelSU turned off (`next_kernelsu = "off"`), or when the full package has no InstallerX | Android's own |

- **Switching**: Change **Package installer** under **System** in the instance settings, or run `modavd set <i> --next-installer installerx|stock`. The choice is saved as `[guest] next_installer` in `modavd.toml` and takes effect at the next cold boot. The first switch to InstallerX restarts the instance once more.
- **Going back to Android's own**: The next cold boot uninstalls InstallerX together with its own settings. Installed apps are not affected. An InstallerX that you had installed in the instance yourself before switching stays.
- **Updates**: Updating the full package does not touch InstallerX inside an instance. To get the package's version, run `modavd set <i> --next-installer installerx` again; it is updated at the next cold boot. InstallerX can also update itself from inside the app. It is replaced by the package's version without asking only when a full package brings another system image that the InstallerX module in the instance does not support: the instance restarts once more, and InstallerX's own settings go back to their defaults.
- **Installs that do not go through it**: The Play Store, `adb install`, and the manager's **Install APK** and game import work the same with either one.
- **When Android cannot start with InstallerX**: If system processes keep crashing, Android's own installer is back within the same boot. If a boot hangs for more than 90 seconds, it is back at the next one. InstallerX is not tried again until you choose it again. `modavd info <i>` and the instance settings say which one is in use and why.
- **When starts are cut short**: After three starts in a row that were ended before Android was up (shut down, force stopped, a power failure), the next one uses Android's own installer. The one after that uses InstallerX again, with its own settings back to their defaults.
- **When the InstallerX module was turned off in KernelSU**: The instance uses Android's own installer. Choosing InstallerX again turns the module on; it takes effect at the next cold boot.
- **Copies and exports**: A copy is the same as its source. An exported archive does not contain `modavd.toml`, so an imported instance has Android's own; choose InstallerX again if you want it.
- **Going back to an older ModAVD**: It does not know this setting and boots with Android's own installer, and Android then deletes InstallerX's own settings. After you update again, InstallerX is used again.

> [!NOTE]
> InstallerX 26.09 has no screen for confirming Google's developer verification. When an app does not pass it, InstallerX only shows “Unknown error”. Use the manager's **Install APK** in that case.
