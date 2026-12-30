# Downloads, updates and components

[简体中文](../zh/maintenance.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

## Standalone download and hashes

- Check the [manager Release](https://github.com/ModAVD/ModAVDManager/releases) for available assets. Windows x64 is required; macOS ARM64 and experimental Linux x64 are built independently and only ship when verified. A manager ZIP is not a full emulator package.
- On Windows choose `ModAVDManager-<M>-win-x64.zip`. Compare `Get-FileHash <ZIP-path> -Algorithm SHA256` with `SHA256SUMS.txt` from that release. After extraction, `modavd-manager.json` identifies manager version M and the file hashes; the executables are `ModAVD.exe` and `tools\modavd.exe`.
- Extract the standalone download into its own folder. Select an existing root with `--root` or `MODAVD_ROOT`; do not overwrite the package files. The macOS component is ad-hoc signed for integrity, without Developer ID signing or notarization.
- The standalone package is for trying a version. It does not change an existing root folder and does not update itself; download a new version and replace it by hand. A full package [update](#updating-modavd) brings its own matching manager.

## Updating ModAVD

`modavd update` updates the full ModAVD package in a root folder (emulator, components, scripts, `ModAVD.exe` and `tools\modavd.exe`). It shares `<root>\.update\` and state files with AUTO-MAS's one-click updater, so an interrupted update on either side can be resumed or rolled back by the other.

> [!IMPORTANT]
> Updates execute only the requested step—nothing fetches online or runs in the background automatically. Only package files are replaced: `avd\`, `sdk\platform-tools`, `sdk\system-images` and `logs\` are untouched; `mas-avd.json` updates only `components.emulator` and appends `updateHistory`. Roots with `sdkRoot` configured in `mas-avd.json` are not updated.

### Standard workflow

```powershell
modavd update status    # inspect local state only (default)
modavd update check     # check latest remote release
modavd update prepare   # download, verify against modavd-manifest.json, and stage (instances may run)
modavd update install   # prepare if needed, then swap files (all instances & manager must be closed)
modavd update recover   # finish or roll back an interrupted swap (also runs before every step)
```

- `install` stops any `modavd mcp` server running on this root automatically (the next AI call starts the new version). If another program holds files open, nothing is modified (exit code `5`) and the staged package stays ready for retry.
- You can cancel a full package download in **Settings → Update**, on the status line or in **Problem reports → History**. For GitHub range downloads, progress includes both completed ranges and bytes received in the current range. After the first bytes arrive, progress below 1% appears as **<1%**. Choosing Cancel shows **Canceling** until cleanup finishes. Once the job shows **Canceled**, you can retry the update or export logs. Cancellation is unavailable after installation is handed off.
- In the manager (**Settings → Update**), once preparation completes, new instance operations are refused. Running instances are shut down cleanly, and installation is handed off to `tools\modavd.exe update install --after-pid … --reopen …` as the manager exits. The manager reopens afterward whether installation succeeded or failed (log: `logs\modavd-update.log`; one-time result stored in `.update\manager-results\<ID>.json`).

On Windows, if ModAVD can identify the installed package but the Next engine files are incomplete, `modavd update check` and the manager's “Check for updates” show whether the same release or a newer one can restore the files. An older release on the update source never causes a downgrade. If a usable package is already staged, the manager still offers that version.

On Windows, when a package includes `qemu-img.exe.manifest`, the manager ensures that the disk tool reloads this manifest after a delta update.

### Linux full package

The Linux x64 full package (`ModAVD-<version>-linux-x64.tar.gz`) is updated only from the manager: run `modavd-gui` from the root folder, then check and install under **Settings** → **Update**. On the command line, `update status` and `update check` work; `prepare`, `install` and `recover` point to the manager.

- The installed files are compared first. If you changed a file of the package or put your own files into its folders, there is no automatic update, and the message lists the files. Once extra files are moved away the update works; back up changed files and [update by hand](#updating-the-linux-full-package-by-hand).
- While `modavd mcp`, another `modavd` command or a separate Fishtank window is open, no instance is shut down. The message names the program and its PID; close it, then click **Update** again. FlutterUI can stay open and connects to the new manager by itself; reopen it to get its new version.
- Only files listed by the old and the new package are replaced. `sdk`, `avd`, `downloads`, `logs`, `mas-avd.json` and any other files of yours stay as they are, and a root with `sdkRoot` can be updated too.
- After a power cut or a killed process during the update, or if the new manager cannot start, the previous version comes back, and Settings shows the reason. What the new manager printed when it started is in `logs/modavd-update.log`.
- The drive of the installation folder must support atomic exchange (ext4, Btrfs and XFS do). If it does not, [update by hand](#updating-the-linux-full-package-by-hand).
- If the root folder is not a full package (for example a standalone manager with your own SDK), Settings says that you have to update it yourself, and nothing is checked online.

#### Updating the Linux full package by hand

Do not unpack a new package over an old one: files that only the old version had would stay behind and block every later automatic update. Do not move `sdk` and `avd` to a new folder either: the disks of the instances hold their full path and may not boot afterwards.

1. Download the Linux x64 full package from the [ModAVD releases page](https://github.com/ModAVD/ModAVD/releases) and unpack it somewhere else.
2. Shut down all instances and close the manager.
3. Move the package's own files out of the root folder: `modavd`, `modavd-gui`, `modavd-manifest.json`, `install-desktop.sh`, `LICENSE`, `LICENSES`, `NOTICE`, `README.md`, `README.en.md`, `ui/fishtank`, `ui/flutter`, and the hidden folder `.modavd-updating` if there is one. Skip what is not there. Leave `sdk`, `avd` and `mas-avd.json` alone.
4. Put the unpacked files into the root folder, without the empty `sdk` folder.
5. Open the manager. Delete the old files you moved away once your instances start as usual.

### Sources and credentials

- **Checking**: Asks MirrorChyan (without the CDK) and GitHub at once, whichever source is chosen. MirrorChyan's answer counts; GitHub's is used when that fails or has no package for this platform. A higher version on GitHub is reported in `github_newer` and `notices`. `--source github` asks only GitHub. Downloads still use the chosen source.
- **Update channel**: Releases only by default. After you choose **Preview** in **Settings** → **Update** → **Update channel**, you also get `X.Y.Z-beta.K` and are offered whichever is newer. Previews come out before the release and may not be fully tested yet. The channel is saved per root folder in `mas-avd.json` and does not affect other root folders.
  - A release is newer than its own previews, so you can update to it directly once it is out. Switching back to releases does not downgrade: the installed preview stays until a newer release is out, and a preview that was already downloaded is no longer installed.
  - Previews are currently available as the Windows package only. Older managers without this setting never see previews; update to a release that has it first.
- **GitHub**: Public updates require no GitHub token. The manager selects the highest version with a package for this platform among the latest 30 stable `ModAVD/ModAVD` releases (100 on Linux). If an anonymous request returns HTTP 403 or 429, it tries the official asset list and release notes for the version GitHub marks as Latest. It proceeds only if the package size, digest and upgrade requirements are available for this platform.
  - Official downloads prefer HTTP Range delta downloads and fall back to the full package when ranges are unsupported, changes exceed 40% or 3,000 files, or verification fails. With mirrors enabled and an official digest available, this switch is silent.
- **MirrorChyan**: Requires a CDK. Windows requests a delta package when the local manifest is valid. macOS always requests a full package. If the download URL request fails, the updater falls back to GitHub and records a notice in `notices`. The Linux full package comes only from GitHub and is always downloaded whole.
- **Secret storage**:
  - **Windows**: CDK and GitHub token are encrypted with Windows DPAPI in `%LOCALAPPDATA%\ModAVD\update-settings.json`.
  - **macOS**: Encrypted with AES-GCM in `~/Library/Application Support/ModAVD/update-settings.json`, with the wrapping key kept in the user's Keychain. If the Keychain is locked or access is denied, saving new credentials fails and the original file stays intact.
  - **Linux**: There is no protected storage, so a CDK or GitHub token cannot be saved, and Settings has neither these nor the update source. The update proxy and the GitHub download mirror are saved in `${XDG_CONFIG_HOME:-$HOME/.config}/ModAVD/update-settings.json`.
  - Switching the update source keeps the saved CDK and GitHub token even if they cannot be decrypted at the time. If the settings file is unreadable, malformed or contains unknown fields, the manager reports a save error and leaves the file intact.
- **Per-run overrides**: `status`, `check`, `prepare` and `install` accept `--source github|mirrorchyan`, `--channel stable|beta` and `--cdk-dpapi <base64>` (never saved, logged or returned; `""` disables any saved CDK for this run). `--automas-version <V>` enforces minimum AUTO-MAS compatibility. When another program calls it this way without `--channel`, the release channel is used.

### Update proxy

In the manager, open **Settings** → **Update** → **Update proxy**, enter the proxy address and save it. Include the port and omit any username or password. An address such as `127.0.0.1:7890` defaults to HTTP. You can also specify `http://`, `https://` or `socks5://`. Clear the address to restore automatic selection. The manager checks for updates again after you save or clear the address.

The manager and `modavd update` share this setting for the current user. By default, the updater checks `HTTPS_PROXY` and `HTTP_PROXY` first, then uses the system's static proxy if neither is set and one is available. Automatic selection respects `NO_PROXY` and does not run PAC scripts.

An explicit proxy applies to GitHub and MirrorChyan update checks and downloads, including redirects, range requests and retries. Requests to loopback addresses go directly to the destination. If the proxy is unreachable, the updater won't fall back to a direct connection. This setting leaves component downloads, app proxies inside instances and other programs unchanged.

### GitHub download mirror

Choose the download order in **Settings** → **Update** → **GitHub download mirror**. The manager and `modavd update` share this setting and can also use the update proxy.

| Mode | Download order for GitHub update packages |
| --- | --- |
| Automatic (default) | Try GitHub first, retaining HTTP Range delta updates. On failure, try `gh-proxy.org`, `ghproxy.net` and `gh-proxy.com` in order |
| Off | Use only official GitHub links |
| Custom | Try the custom mirror, then GitHub, then the built-in mirrors, skipping duplicate addresses |

Mirror downloads always use the full package, support resumption and require verification against the official digest. If either the official link or the digest is missing, the updater uses only official sources. It switches automatically on download failure and reports an error only after all sources fail. Cancellation or a disk error stops the download immediately.

Mirrors can see the public download URL and the outgoing IP address. The updater sends them no GitHub token or CDK. Version checks, MirrorChyan requests and component downloads bypass these mirrors. If MirrorChyan falls back to a GitHub download, the order above applies. Neither saving the setting nor checking for updates verifies mirror availability.

The custom HTTPS prefix can include a subpath and an optional trailing `/`. Omit credentials, query strings and fragments. With `https://mirror.example/proxy/` as the prefix, the manager appends the full GitHub package URL as shown below.

```text
https://mirror.example/proxy/https://github.com/ModAVD/ModAVD/releases/download/v0.60.1/ModAVD-0.60.1-win-x64.zip
```

### Progress output (`--json`)

With `--json`, stderr progress events add a `progress` object:

```json
{"time":"…","level":"info","msg":"…","progress":{"stage":"downloading","percent":12.3,"done_bytes":123,"total_bytes":1000}}
```

`stage` is `checking` (`check` only), `downloading`, `extracting`, `verifying` or `installing`. `downloading` emits real progress immediately (~every 2 s, guaranteed final line); other stages emit one starting line with `percent: -1`. `--quiet` suppresses info-level progress.

### macOS

There is no full macOS package to update. See the [macOS guide](macos.md#updates).

## Fetching the Google components

Google's `adb` (`platform-tools 37.0.1`) and system images are covered by the Android SDK License Agreement and are not redistributed with ModAVD. Fetch them with `modavd components fetch` or **Components → Download**.

| Platform | `components fetch` | What is fetched |
| --- | --- | --- |
| Windows x64 | Supported | `adb` and Android 17 Google Play system image (~`2.2 GB`). Android 14 and Classic Store downloads are retired; existing files keep working. |
| Apple Silicon macOS (cgo build) | Supported | `adb` and the Android 17 Google Play `arm64-v8a` image (~`2.2 GB`). Does not download the engine. |
| Linux x64 | Unsupported | Prepare the SDK manually per the [Linux x64 guide](linux.md#preparing-the-root-folder-and-sdk). |

### License and mirrors

- First fetches and prints the full license text from `repository2-3.xml` (and `sys-img2-3.xml` on macOS), continuing only after you type `y`.
- Pass `--accept-license` for unattended runs (still fetches and prints the full license). With `--json`, `--accept-license` is **mandatory** or the command returns `usage` (exit code `2`).
- Default mirror order: `googledownloads.cn` → Tencent Cloud mirror → `dl.google.com`. Save a default with `components source [auto|googledownloads_cn|tencent|google]`, or override once with `--mirror ID` or `--mirror-url URL`.

### Resumption, verification and safety

- Shares the downloader with `update`: writes `.part` files, resumes with HTTP Range, sends `Accept-Encoding: identity` (rejects compressed replies), allows up to 10 redirects and identifies as `ModAVDManager/<version>`.
- HTTP 4xx, size mismatches, compressed bodies or timeouts switch immediately to the next mirror; other errors retry up to 3 times per mirror (3 s apart).
- Default timeouts: `--connect-timeout 20`, `--stall-timeout 30`, `--manifest-timeout 40` seconds (`update` has no timeout flags yet).
- Proxy order: `HTTPS_PROXY` / `HTTP_PROXY` env vars → manual Windows "Internet Options" proxy (`NO_PROXY` applies to both; PAC is unsupported).
- Extracts into `sdk\.staging\`, verifies key files, versions and pinned hashes, then moves into place. Incomplete old directories are renamed to `<dir>.incomplete-<time>` and preserved. Zips are deleted after install unless `--keep-downloads` is passed.
- Refuses upfront on non-ASCII paths, non-ModAVD roots, `sdkRoot` overrides or insufficient disk space (download + unpacked + `500 MB` spare).
- Writes only to `downloads\`, `logs\fetch-components.log` (plus `.lock`), `sdk\.staging\` and component directories. Touches neither the adb server nor the registry and needs no administrator rights.

### `status`, `check` and `prune-legacy`

- `components status` and `check` use AUTO-MAS's lighter presence check (key files exist); `fetch` performs stricter verification (non-empty, pinned hashes and versions), so `fetch` may occasionally reinstall a component that `status` marks present.
- On Windows, `check`'s `ready` reflects whether **existing** instances can start: if only Classic instances exist with complete Android 14 components, `ready` is true (missing Android 17 is only a new-instance hint). Empty roots or roots with Next instances require Android 17.
- `modavd components prune-legacy [--yes]` lists or removes leftover Android 17 debug preview images and Store files from version `0.51`.

## Google Play Store

- **Next engine on Windows (Android 17)**: Play Store is built in. `modavd playstore <i> status` returns `built-in` even when stopped; `install` / `uninstall` are unsupported.
- **Apple Silicon macOS**: `modavd components fetch --engine next` installs the Android 17 image with the Store built in. No separate Store download or import is needed.

### Classic engine on Windows (Android 14)

The Classic Google APIs image omits the Play Store. Five files (Store, Google-signed Play services, GSF, Partner Setup, and the Store's fs-verity certificate) are placed into the execution bridge's writable overlay:

1. **Prepare the five files** (`sdk\playstore\`; optional, never required by `check`):
   - **Import your own files**: Windows no longer offers Android 14 Store downloads. Run `modavd components import-playstore <file or folder>…` (or **Components → Optional components → Choose files…** in the manager, shown while an Android 14 instance exists) with the official `x86_64-34_r14.zip` (1,510,752,654 bytes) or the five files directly. Read-only, no download, no license prompt; any mismatch or missing file fails with exit code `9`.
2. **Install / uninstall**:
   - `modavd playstore <i> install`: Requires the execution bridge and the five files. Replaces test-signed components, hides `LicenseChecker`, and cold-boots once.
   - `modavd playstore <i> uninstall`: Disables the Store, removes updates and added files, cold-boots, and restores the placeholder. Uninstall the Store before uninstalling the execution bridge.
   - If installation fails partway and cannot roll back completely, status becomes `partial`; rerun `install` to finish or `uninstall` to remove.
3. **Uncertified device registration**:
   - If signing in reports an uncertified device, run `modavd playstore <i> gsfid` online to obtain decimal/hex IDs, then register at <https://www.google.com/android/uncertified/>. Or open **Play Store** in the instance settings of the manager and follow the steps at the bottom, which copy the ID and open the registration page. If `no_gsf_id` is returned, wait 1–2 minutes online and retry.
   - Games enforcing Play Integrity usually fail because the image is a `userdebug` build with test keys.

## KernelSU (experimental)

> [!CAUTION]
> Third-party KernelSU modules run with **root privileges** inside the guest—use trusted sources only. Enabling KernelSU leaves existing root indicators and adds the KernelSU Manager app and kernel module, which some games detect and penalize.

- **Windows Classic engine (Android 14, API 34)**:
  1. Prepare the five assets (`kernelsu.ko`, `ksuinit`, `ksud`, KernelSU Manager APK, `meta-overlayfs.zip`): download via **Components → Optional components** (shown while an Android 14 instance exists) or run `modavd components fetch --kernelsu` on its own (official LKM from [ModAVDKernelSU](https://github.com/ModAVD/ModAVDKernelSU/releases), checked against pinned size and SHA-256; it **cannot** be combined with `--engine`, `--accept-license`, `--mirror` or any other `fetch` option, or it exits with `usage` / code `2`). For locally built modules, run `modavd components import-ksu <file or folder>… --lkm-sha256 <SHA256>` (must match the exact kernel release).
  2. Enable and manage modules per instance:

     ```powershell
     modavd ksu 0 install
     modavd ksu 0 status
     modavd ksu 0 modules
     modavd ksu 0 module install <module.zip>… [--no-reboot]
     modavd ksu 0 module remove <id> [--no-reboot]
     ```
  3. Recover or remove: Run `modavd ksu 0 uninstall` to restore stock boot (keeps guest apps and data by default). Pass `--purge --yes` to remove managed KernelSU data and the Manager app while preserving the shared module directory.

  All of this is also under **KernelSU** in the instance settings of the manager: enable it, list, install or uninstall modules, and turn it off. Once it is off, the KernelSU app and grants that were kept can still be deleted there.
- **Windows Next engine (Android 17)**: KernelSU is bundled with the full package and enabled by default to give `adb shell` root access. See [App Root](instances.md#app-root-next-engine) and `next_kernelsu` in `modavd.toml`.
- **Linux Next**: The [Linux guide](linux.md#device-profiles-and-arm64-translation) lists the files and requirements for optional features.

Classic and Next use the organization mirrors for upstream KernelSU 3.3.1 and 3.3.2 respectively, with filenames, sizes, and hashes unchanged. The Classic meta-overlayfs download still comes from its own upstream project.

**Known issue**: System calls are roughly `12–25%` slower with KernelSU enabled (frame-rate impact is unmeasured; see [ModAVD/ModAVD#311](https://github.com/ModAVD/ModAVD/issues/311)). Use a non-KernelSU instance for benchmarks.

## adb authorization

Android only lets computers on its list connect with adb. The list is `/data/misc/adb/adb_keys` in the guest. Google Play instances on the Windows new engine add this PC's public key to it at every boot. After moving to another PC, or after adb has made a new key pair, restarting the instance is enough to connect again. The same goes for tools that use the same key, such as MAA.

- **Which key**: `%USERPROFILE%\.android\adbkey.pub` of the Windows user who runs the manager, only the key itself without the user and computer name after it. The private key `adbkey` is never read. If the file does not exist yet, the manager first starts the private adb server, and adb makes it; without it nothing happens.
- **How**: The key enters the guest with the boot ramdisk (`<root>\guest-patches\ksu-*.img`) and is written before the Android framework starts. A key that is already listed is not written again, and the keys of other computers are neither removed nor changed. Once Android has booted, its rule to drop computers that have not connected for 7 days is turned off.
- **An authorization that has expired already**: Android drops an expired key while it starts, and the guest program can only add it again once the boot is complete. That one boot may still show the dialog, and the manager presses **Allow** by itself. From the next boot on, the authorization no longer expires.
- **Conditions**: The data disk is not encrypted, and `next_kernelsu` and `next_control` are both on. Otherwise it works as before: only the key handed over on the first boot is valid, and others have to be allowed in the dialog.
- **Turning it off**: Set `next_control = "off"` under `[guest]` in the instance's `modavd.toml`; it takes effect at the next cold boot. To remove keys that are already listed, choose **Revoke USB debugging authorizations** in the developer options. With `next_control` on, the next boot adds this PC's key again.
