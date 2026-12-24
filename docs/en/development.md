# Development guide

[简体中文](../zh/development.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

This guide is for ModAVDManager contributors. For usage instructions, see the [documentation index](README.md). Repository rules are summarized in [AGENTS.en.md](../../AGENTS.en.md).

## Code layout

### Entry points

| Output | Source | Role |
| --- | --- | --- |
| `modavd.exe` / `modavd` | `main.go`, `internal/cli` | CLI and stdio MCP server (no GUI dependencies). |
| `ModAVD.exe` / `modavd-gui` | `cmd/modavd-gui`, `internal/ui` | Graphical manager (local HTTP server and platform window hosts). |
| `modavd-proxyd` (guest) | `cmd/modavd-proxyd` | Guest-side Linux daemon for per-app proxying, embedded at build time. |

### Internal packages (`internal/`)

| Layer | Packages | Responsibilities |
| --- | --- | --- |
| Root & instance model | `root`, `avd`, `engine`, `jsonord` | Root layout, `mas-avd.json`, port and platform tables, engine specs (`classic`/`next`), instance files and order-preserving JSON (byte-compatible with AUTO-MAS). |
| Runtime & control | `emu`, `adb`, `errs`, `buildinfo`, `logx` | Lifecycle, state machine, tuning, execution bridge, disk ops, error/exit codes, hidden helper routing, version and protocol (`Protocol = 2`). |
| Platform abstraction | `win`, `macos`, `linux`, `host`, `posix`, `uiwindow` | Processes, ports, locks, detached spawning, tray, Wails/GTK window subprocesses, DPAPI/Keychain encryption. |
| Guest patches & scripts | `guest`, `vkfix`, `ndkfix`, `hmfix`, `guestpatch`, `apk`, `regional` | Guest scripts (`internal/guest/scripts/*.sh` kept in sync with AUTO-MAS `res/avd/guest/`), Vulkan/ARM/graphics patches, IME and regional helper. |
| Features & extensions | `appproxy`, `bosskey`, `bootscreen`, `diagnostics`, `gamesource`, `instsettings`, `kernelsu`, `keymap`, `playstore`, `theme`, `usage`, `windowrec` | Per-app proxy, boss keys, boot overlay, diagnostics retention, game import, `modavd.toml`, KernelSU, keymaps, Play Store, themes, disk usage. |
| Network & maintenance | `download`, `components`, `update`, `report` | Resumable downloader, Google/Store/KernelSU components, full-package updates and handoff, config summaries and problem reports. |
| Interfaces & tooling | `cli`, `mcp`, `ui`, `i18n`, `tools`, `testutil` | CLI dispatch, dual-protocol MCP server, HTTP API and embedded web UI (`internal/ui/web/`), translations, packaging helpers (`mkzip`). |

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
- **Manager releases**: The development version is not a published release. The release build writes the tag version and regenerates Windows resources in a temporary copy only. See [manager component releases](../component-release.en.md).

### Linux x64 (`build.sh`)

Build the CLI, GTK desktop manager or browser-only edition independently (outputs to `out/linux-x64/`, override with `OUT_DIR`):

```sh
./build.sh          # build cli and gui
./build.sh cli      # out/linux-x64/modavd (CGO_ENABLED=0)
./build.sh gui      # out/linux-x64/modavd-gui (CGO_ENABLED=1 -tags gtk3)
./build.sh browser  # out/linux-x64/modavd-gui-browser (CGO_ENABLED=0)
```

See [Linux x64 guide](linux.md#requirements) for GTK/WebKitGTK build dependencies.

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

When modifying scripts under `internal/ui/web/` or of the phone page, `internal/ui/phone/web/`, run the corresponding Node tests locally:

```sh
node --test scripts/test_*.mjs
# Module-based tests require --experimental-vm-modules
```

### Optional test environment variables

Always use temporary root folders in tests—never read or touch production roots or real user data.

| Variable | Purpose |
| --- | --- |
| `MODAVD_TEST_TMP` | Overrides the temp directory (per-package subfolders). |
| `MODAVD_TEST_PYTHON` | Python 3 binary for AUTO-MAS byte-for-byte comparison tests. |
| `MODAVD_TEST_IME_APK_DIR` | Directory containing `modavd-ime.apk` and `modavd-ime-testapp.apk`. |
| `MODAVD_TEST_LIVE` | Set to `1` only for tests touching live emulators/ADB (leave unset normally). |
| `MODAVD_TEST_METADATA` / `MODAVD_TEST_SDK` | Alternate `mas-avd.json` / SDK directory for fixture tests. |
| `MODAVD_TEST_VKLIBS` / `MODAVD_TEST_NDKLIBS` / `MODAVD_TEST_HMLIBS` | Directories holding original and patched libraries for byte-level patch tests. |

### CI pipeline

[.github/workflows/ci.yml](../../.github/workflows/ci.yml) runs on PRs, merge queue, `release/**` pushes and manual dispatches (PRs touching only `*.md` and `changelog.d/` skip Go/Node steps while keeping repository checks):

- **`windows-2025`**: `scripts/privacy.py`, `scripts/test_measure_trim.py`, Node UI tests, `gofmt`, `go test ./internal/i18n ./cmd/modavd-gui`, `go vet`, `scripts/ci-gotest.ps1` (retries allowed only for `scripts/ci-retry-allowlist.txt`), and `build.ps1`.
- **`ubuntu-24.04`**: `go vet` (plus cross-vet for `GOOS=darwin GOARCH=arm64`) and `go test` with `MODAVD_REQUIRE_INSTALLERX_SH=1`.
- **`macos-15`**: Native `go vet` and `go test`. PRs share a runner with the preview in [release.yml](../../.github/workflows/release.yml). Branch pushes and manual runs use `ci.yml`. The merge queue skips these checks.
- **Standalone jobs**: `shared-scripts` (checks `changelog.d` fragments and byte equality of `scripts/privacy.py` with upstream `ModAVD/ModAVD`), `create-cancel`, and `zizmor`.

### Guest checks and helper rebuilds

- **Regional guest acceptance**: `python scripts/test_regional_guest.py --root <fresh-test-root> --legacy-cli <old-cli> --lock <lock-file>` (requires `portBase: 34100`, `adbServerPort: 34198`, `scriptAdbServerPort: 34199`, `shareDefaultAdbServer: false`).
- **Keepalive guest check**: Push `scripts/test_app_keepalive_guest.sh` to an Android 14 test instance and run `sh test_app_keepalive_guest.sh /data/local/tmp/modavd-app-keepalive.sh` (~70 s).
- **Regional helper DEX**: Prebuilt DEX is committed; regular builds need no Java or Android SDK. After editing `internal/guest/regional/Regional.java`, run `python internal/guest/regional/generate.py --r8 <r8-8.3.37.jar> --check`.
- **CLDR table**: Regenerate with `python internal/regional/generate.py <windowsZones.xml>`.

## Internationalization

User-facing text in Go source is written in Chinese and serves directly as the translation key. After adding or editing strings:

```sh
go test ./internal/i18n -run TestCatalog -update
```

Fill in new empty entries in `internal/i18n/locales/en/`. `TestCatalog` verifies completeness, stale keys, format-verb parity and unwrapped Chinese in web pages. Machine-readable output (`--json`, MCP, error codes) and logs/reports remain Chinese. See [internal/i18n/README.md](../../internal/i18n/README.md) for guidelines and glossary.

## Contributing

- **Issues and PRs**: File bugs and requests in [ModAVD Issues](https://github.com/ModAVD/ModAVD/issues) under "Manager and CLI"; this repository accepts PRs only. Discuss large changes in an issue first.
- **Changelog fragments**: User-visible changes add `changelog.d/<name>.<feat|fix|change|remove>.md` in the same PR with two lines: Chinese, then English.
- **Bilingual docs**: Keep `README.md` / `README.en.md` and matching files under `docs/zh/` and `docs/en/` synchronized section by section.
- **Contracts**: `--json`, exit codes and MCP schemas are public contracts; add fields freely, and bump `Protocol` in `internal/buildinfo` when changing meanings or removing items.
- **Privacy scanner**: `scripts/privacy.py` must stay byte-identical to `ModAVD/ModAVD` (edit upstream first); only `scripts/privacy-allowlist.json` belongs to this repository.
- **Commits & guidelines**: Use your GitHub noreply email when possible. General conventions match [ModAVD CONTRIBUTING.en.md](https://github.com/ModAVD/ModAVD/blob/main/CONTRIBUTING.en.md) and [Development: the manager and the CLI](https://modavd.github.io/en/develop/manager).
