# Development guide

[简体中文](../zh/development.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

This guide is for ModAVDManager contributors. For usage instructions, see the [documentation index](README.md). Repository rules are summarized in [AGENTS.en.md](../../AGENTS.en.md).

## Code layout

### Entry points

| Output | Source | Role |
| --- | --- | --- |
| `modavd.exe` / `modavd` | `main.go`, `internal/cli` | CLI and stdio MCP server (no GUI dependencies). |
| `ModAVD.exe` / `modavd-gui` | `cmd/modavd-gui`, `internal/ui` | Graphical manager (local HTTP server and platform window hosts). On Windows it hands commands to `internal/cli`. |
| `modavd-proxyd` (guest) | `cmd/modavd-proxyd` | Guest-side Linux daemon for per-app proxying, embedded at build time. |
| `modavd-preinit` (guest) | `cmd/modavd-preinit` | Small program that Android 17 runs first when it boots. It saves two seconds of waiting in first-stage init and starts the guest side of the shutdown channel that does not need adb; the same program adds the adb authorization, clears the marker that an unfinished boot with Digitalis leaves and starts the scripts that run after a boot (`internal/guestctl`); `build.ps1` embeds it, and it goes into the ramdisk with KernelSU. |

### Internal packages (`internal/`)

| Layer | Start here | Responsibilities |
| --- | --- | --- |
| Root & instance model | `root`, `avd`, `engine` | Root layout, `mas-avd.json`, port and platform tables, engine specs (`classic`/`next`) and instance files (byte-compatible with AUTO-MAS). |
| Runtime & control | `emu`, `adb`, `errs` | Lifecycle, state machine, tuning, disk operations, error and exit codes. The version and protocol number are in `buildinfo`. |
| Platform abstraction | `host`, `hostdns`, `uiwindow` | Processes, ports, file locks, detached spawning, encryption. The platform implementations are in `win`, `macos`, `linux` and `posix`; `hostdns` checks the computer's DNS servers; `uiwindow` is the Wails window subprocess on Windows. |
| Guest patches & scripts | `guest`, `guestpatch` | Guest scripts (`internal/guest/scripts/*.sh` kept in sync with AUTO-MAS `res/avd/guest/`) and guest library patches. |
| Features & extensions | `instsettings`, `keymap`, `gamesource`, `phone` | `modavd.toml`, key mapping profiles, game import sources, phone access. |
| Network & maintenance | `download`, `components`, `update`, `report` | Resumable downloads, Google components, full-package updates and handoff, config summaries and problem reports. |
| Interfaces | `cli`, `mcp`, `ui`, `i18n` | CLI dispatch, MCP server, HTTP API and embedded web UI (`internal/ui/web/`), translations. |

For the other packages, read the package comment with `go doc ./internal/<package>`.

Some features are in two places. `playstore`, `regional`, `appproxy`, `bosskey`, `diagnostics` and `kernelsu` under `internal/` hold the feature's own rules, data and formats. The part that checks and acts on an instance is in `internal/emu/`: the first three have the same name there, boss keys are in `window`, diagnostics in `diag` and KernelSU in `ksu`. `internal/appproxy` also contains the proxy daemon that runs inside the instance (`cmd/modavd-proxyd` calls it); `internal/emu/appproxy` saves the settings, pushes the daemon into the instance and reads its status.

`internal/tools/` is not a package: each folder in it is a small program for building or testing. `testutil` holds helpers shared by the tests.

For `internal/emu`, start with the [package index](../../internal/emu/README.md) and [root entry points](../../internal/emu/ROOT_FILES.md). Keep independently testable behavior and tests in the owning package. Manager selects instances, holds locks and coordinates calls across packages. After adding or moving files, check the indexes and dependencies with the [layout workflow](../../.AGENT/skills/maintain-emu-layout/SKILL.en.md).

## Building

### Windows x64 (`build.ps1`)

Requires Go `1.26.5` (exact match with `toolchain` in `go.mod`) and PowerShell 7 (`pwsh`):

```powershell
pwsh -NoProfile -File build.ps1          # -> out\ModAVD.exe, out\tools\modavd.exe
pwsh -NoProfile -File build.ps1 -Test    # run go vet and go test first
pwsh -NoProfile -File build.ps1 -Out <dir> -Go <path-to-go1.26.5>
```

- **Toolchain check**: Uses `-Go`, then `MODAVD_GO`, then `go` on `PATH`; exits on version mismatch.
- **Reproducible builds**: Uses `-trimpath -buildvcs=false` with no `-ldflags -X` version stamps (`internal/buildinfo/buildinfo.go` holds the version). Runs `go mod download && go mod verify`, then builds with `GOPROXY=off`.
- **Symbols & version info**: Host executables omit `-s -w` to reduce antivirus false positives. Icons, manifests and version metadata come from committed `rsrc_windows_amd64.syso` files (root and `cmd/modavd-gui/`). After changing `internal/buildinfo`, icons or manifests, rerun `go generate ./cmd/modavd-gui` and commit both `.syso` files.
- **Line endings**: `.gitattributes` enforces LF on text files so `go:embed` bytes stay identical.
- **Dependencies**: `github.com/pelletier/go-toml/v2`, `github.com/wailsapp/wails/v3`, `golang.org/x/sys` (see `go.mod` / `go.sum`). Upgrade Wails v3 separately from routine monthly Go module updates.
- **Manager releases**: The release build writes the tag version and regenerates Windows resources in a temporary copy only. See [manager component releases](../component-release.en.md).

### Linux x64 (`build.sh`)

Both programs are built with `CGO_ENABLED=0` and need no C compiler or graphics library (outputs to `out/linux-x64/`, override with `OUT_DIR`):

```sh
./build.sh      # build cli and gui
./build.sh cli  # out/linux-x64/modavd
./build.sh gui  # out/linux-x64/modavd-gui
```

Linux and macOS ship only the back end (CLI, HTTP API, MCP) and the manager page, which opens in the browser. Desktop front ends come from the community: [FlutterUI](https://github.com/ModAVD/ModAVD-FlutterUI) for Linux and [ModAVD-Mac-UI](https://github.com/ModAVD/ModAVD-Mac-UI) for macOS. Do not add native windows for these platforms to this repository.

## Testing

### Local checks

```sh
gofmt -l .
go vet ./...
go test ./...
```

Cross-platform checks (run `go vet` only when `GOOS` is set):

```sh
GOOS=darwin GOARCH=arm64 go vet ./...
GOOS=linux GOARCH=amd64 go vet ./...
```

Use Node 24 in a Git checkout to reproduce the CI groups and VM flags. The first command runs the Windows page tests and the second runs the creation and cancellation tests from the Ubuntu job.

```sh
node scripts/ci_ui.mjs checks
node scripts/ci_ui.mjs create-cancel
```

When adding or moving an entry, stage it in Git and update the [group list](../../scripts/ci_ui.mjs). Both jobs check the tracked files matching `scripts/test_*.mjs` and `tests/ui/test_*.mjs`. Each entry must appear exactly once and each group must have at least one entry.

When modifying scripts under `internal/ui/web/` or of the phone page, `internal/ui/phone/web/`, run the corresponding Node tests locally:

```sh
node --experimental-vm-modules --test scripts/test_*.mjs
```

On Windows, use [tests/guards/](../../tests/guards/) to check that the download and resolution tests catch regressions. The first two Python commands run the original tests, then use Go's `-overlay` to introduce one fault at a time without editing the source files. The last command tests how the resolution script interprets results offline, without Go.

```powershell
$out = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString("N"))
python -B -I -X utf8 tests/guards/test_download_guards.py --out "$out/download.json"
python -B -I -X utf8 tests/guards/test_resolution_guards.py --out "$out/resolution.json"
python -B -I -X utf8 tests/guards/test_resolution_guard_results.py
```

The Windows disk compaction checks live in [tests/verify/](../../tests/verify/). See the [compaction contract](../protocols/COMPACT.md) for the real-image and offline test commands.

### Optional test environment variables

Always use temporary root folders in tests—never read or touch production roots or real user data.

| Variable | Purpose |
| --- | --- |
| `MODAVD_TEST_TMP` | Overrides the temp directory (per-package subfolders). |
| `MODAVD_TEST_PYTHON` | Python 3 binary for AUTO-MAS byte-for-byte comparison tests. |
| `MODAVD_TEST_IME_APK_DIR` | Directory containing `modavd-ime.apk` and `modavd-ime-testapp.apk`. |
| `MODAVD_TEST_QEMU_IMG` | `qemu-img` for the instance archive round-trip tests, with `qemu-io` in the same folder (defaults to `PATH`). |
| `MODAVD_TEST_LIVE` | Set to `1` only for tests touching live emulators/ADB (leave unset normally). |
| `MODAVD_TEST_METADATA` / `MODAVD_TEST_SDK` | Alternate `mas-avd.json` / SDK directory for fixture tests. |
| `MODAVD_TEST_VKLIBS` / `MODAVD_TEST_NDKLIBS` / `MODAVD_TEST_HMLIBS` | Directories holding original and patched libraries for byte-level patch tests. |

### CI

Besides the local checks above, run this before you submit:

```sh
python -B -I -X utf8 scripts/privacy.py .
```

After changing Go code, also run `archcheck`. CI runs it, and a plain `go test ./...` does not include it:

```sh
go test -count=1 -tags=archcheck ./scripts/archcheck -args "-targets=linux,windows,darwin-nocgo"
```

It checks which packages import each other, and it counts exceptions such as platform checks; see [Engine dependency checks](../../scripts/archcheck/README.en.md). The full CI steps are in [ci.yml](../../.github/workflows/ci.yml). The native macOS tests of a pull request and the packaging previews for all three platforms are in [release.yml](../../.github/workflows/release.yml). Pull requests that change only `*.md` and `changelog.d/` skip the Go and Node tests, but the merge queue runs them. So after changing `README.md` or `ROOT_FILES.md` in `internal/emu`, run `go test ./scripts/archcheck -run TestEmuLayout` locally, and after changing `internal/ui/API.md` or `API.en.md`, run `go test ./internal/ui ./cmd/modavd-gui -run "TestAPIDoc|TestStateFileKeepsItsFormat"`.

### Checks after a Wails upgrade

Upgrade Wails v3 in a pull request of its own. Afterwards run the built `ModAVD.exe` on Windows and go through this list:

- **WebView2 version**: If the new Wails needs a newer runtime, change `minimumWebView2Version` in `internal/ui/window.go`. With an older runtime, or with `MODAVD_UI_WINDOW=edge` set, an Edge app window opens instead, or the default browser if there is no Edge.
- **Window class**: The manager finds its own window by the class `WailsWebviewWindow`. If Wails changes its default class, change `wailsWindowClass` too, and check that the tray can hide and bring back the window.
- **Title bar**: Dragging, minimizing, maximizing, restoring and closing work, and the maximize icon follows the state. After switching between light, dark and system, the window background before the page loads has the matching color.
- **Scaling**: Move the window between displays at 100% and 150%. Text stays sharp and clicks land on the buttons.
- **Files and links**: The file dialogs for importing and exporting instances open, and external links on the page open in the default browser.
- **Tray**: Closing the window leaves the program in the tray. A left click shows the window, a double click shows or hides it, and **Open manager** and **Exit** in the context menu work.
- **Boss keys**: They hide and restore instance windows. After exiting from the tray, hidden instance windows are shown again.
- **Update handoff**: After updating the full package from **Settings**, the old window closes and the new manager opens by itself.
- **Exit**: After the main manager process ends, the window closes too and leaves no WebView2 process behind.

### Guest checks and helper rebuilds

Both the resolution and regional checks rely on Python assertions. Run them without `-O` or `-OO`. Run `python -B -I -X utf8 scripts/test_guest_isolation.py` to check isolation offline.

- **Display resolution checks** run with `python scripts/test_resolution_guest.py --root <fresh-test-root> --legacy-cli <old-cli> --out <report-path>`. Use a Windows test root with its own SDK copy and no instances. Give it private `portBase`, `adbServerPort` and `scriptAdbServerPort` values in `mas-avd.json` and set `shareDefaultAdbServer` to the boolean `false`.
- **Regional guest acceptance**: `python scripts/test_regional_guest.py --root <fresh-test-root> --legacy-cli <old-cli> --lock <lock-file>` (requires `portBase: 34100`, `adbServerPort: 34198`, `scriptAdbServerPort: 34199`, `shareDefaultAdbServer: false`).
- **Keepalive guest check**: Push `scripts/test_app_keepalive_guest.sh` to an Android 14 test instance and run `sh test_app_keepalive_guest.sh /data/local/tmp/modavd-app-keepalive.sh` (~70 s).
- **Regional helper DEX**: Prebuilt DEX is committed; regular builds need no Java or Android SDK. After editing `internal/guest/regional/Regional.java`, run `python internal/guest/regional/generate.py --r8 <r8-8.3.37.jar> --check`.
- **CLDR table**: Regenerate with `python internal/regional/generate.py <windowsZones.xml>`.

## Internationalization

User-facing text in Go source is written in Chinese and serves directly as the translation key. After adding or editing strings:

```sh
go test ./internal/i18n -run TestCatalog -update
```

Fill in new empty entries in `internal/i18n/locales/en/`. `TestCatalog` verifies completeness, stale keys, format-verb parity and unwrapped Chinese in web pages. Machine-readable output (`--json`, MCP, error codes) and logs/reports remain Chinese. See the [translation guide](../i18n.md) and [table of terms](../i18n.md#terms).

## Writing error messages

Use one neutral, matter-of-fact sentence with the key numbers. For example, “The graphics driver is too old (currently 526.47) and needs to be updated to 553.35 or later.” If the cause is unknown, say “The cause could not be identified” without guessing. Avoid jargon such as qemu-img, WHPX, adb, stderr, exit code, pid and overlay. Use the exact name shown by Windows for any feature you must mention.

Give one action the user can take and say where to click. If there is no fix, explain the limitation and offer a workaround. Avoid vague advice like “Contact your administrator”, apologies and exclamation marks.

```go
return errs.Newf(errs.LaunchFailed, "ModAVD 实例 %d 的模拟器启动后意外退出，没能识别原因", i).
    WithOutput(output)
```

Put logs, command output and exit codes in `WithOutput` and advice in `WithAdvice`. Preserve the cause with `errs.Wrap(code, err, message)` without copying output. `errs.OutputOf(err)` joins nonempty outputs with newlines, outermost first and left to right across joined errors. `Error()` omits raw output. Use `errs.LogText(err)` for diagnostic logs. The check in `internal/errs/output_guard_test.go` flags raw output inserted directly into messages. All calls must pass.

## Contributing

- **Issues and PRs**: File bugs and requests in [ModAVD Issues](https://github.com/ModAVD/ModAVD/issues) under "Manager and CLI"; this repository accepts PRs only. Discuss large changes in an issue first.
- **Changelog fragments**: User-visible changes add `changelog.d/<name>.<feat|fix|change|remove>.md` in the same PR with two lines: Chinese, then English.
- **Bilingual docs**: Keep every `X.md` / `X.en.md` pair and matching files under `docs/zh/` and `docs/en/` synchronized section by section.
- **Contracts**: `--json`, exit codes and MCP schemas are public contracts; add fields freely, and bump `Protocol` in `internal/buildinfo` when changing meanings or removing items.
- **Privacy scanner**: `scripts/privacy.py` must stay byte-identical to `ModAVD/ModAVD` (edit upstream first); only `scripts/privacy-allowlist.json` belongs to this repository.
- **Commits & guidelines**: Use your GitHub noreply email when possible. General conventions match [ModAVD CONTRIBUTING.en.md](https://github.com/ModAVD/ModAVD/blob/main/CONTRIBUTING.en.md) and [Development: the manager and the CLI](https://modavd.github.io/en/develop/manager).
