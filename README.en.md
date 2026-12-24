# ModAVDManager

[简体中文](README.md) | **English**

<!-- README.md and README.en.md match section by section: if you change one, change the other in the same PR. -->

ModAVDManager is the manager repository for the [ModAVD](https://github.com/ModAVD/ModAVD) Android emulator. It provides a graphical manager, a CLI and an MCP server to check your host, manage instances, install apps, view the screen and logs, and integrate with scripts, [AUTO-MAS](https://github.com/AUTO-MAS-Project/AUTO-MAS) and AI assistants.

> [!NOTE]
> These docs track the current source tree and may describe unreleased features. For a published release, refer to its [release notes](https://github.com/ModAVD/ModAVDManager/releases).

## Core components

| Component | Binary (Windows / Linux) | Purpose |
| --- | --- | --- |
| Graphical manager | `ModAVD.exe` / `modavd-gui` | Day-to-day management: instance cards, start/stop, display and performance settings, screen viewer, logs, component checks, problem reports and updates. |
| Command-line tool | `tools\modavd.exe` / `modavd` | Scripting and advanced control: full instance lifecycle, disk maintenance, per-app proxy, execution bridge, component fetching, diagnostics and machine-readable JSON output. |
| MCP server | `modavd mcp` | Stdio-based Model Context Protocol server for AI assistants such as Claude Code to inspect and operate instances. |

`cmd/modavd-proxyd/` is the guest-side Linux helper embedded in host executables to power the [per-app proxy](docs/en/instances.md#per-app-proxy).

## Platform support

| Platform | Status | Manager window | Entry point & notes |
| --- | --- | --- | --- |
| Windows x64 | Primary | Wails native window → Edge app window → default browser | Extract the [full ModAVD package](https://github.com/ModAVD/ModAVD/releases) and double-click `ModAVD.exe`. Supports creating Next engine (Android 17) instances and running existing Classic (Android 14) instances. |
| Apple Silicon macOS | Native build | Default browser (optional `--chrome-window`) | Open `ModAVD.app` in the package root. Android 17 Next (`arm64-v8a`) only. Instances start headless by default. |
| Linux x64 | Experimental | GTK desktop window or browser | Android 17 Next only. See the [Linux x64 guide](docs/en/linux.md) for the SDK, KVM and optional instance window. |

## Quick start

### Graphical manager

- **Windows x64**: Extract the [full ModAVD package](https://github.com/ModAVD/ModAVD/releases) and double-click `ModAVD.exe`. On first use, open **Components** in the top bar to [fetch Google components](docs/en/maintenance.md#fetching-the-google-components) before creating an instance.
- **macOS (arm64)**: Open `ModAVD.app` in the package root (see [macOS](docs/en/manager.md#macos)).
- **Linux x64**: Follow the [Linux x64 guide](docs/en/linux.md) to download or build the manager, then run `./modavd-gui --root <directory>`.

### Command line

Open PowerShell in the Windows package root (the folder containing `mas-avd.json`, `sdk\` and `avd\`):

```powershell
.\tools\modavd.exe check
.\tools\modavd.exe list
.\tools\modavd.exe help start
```

### Standalone manager package

To test a different manager version against an existing ModAVD package, [download and verify the standalone package](docs/en/maintenance.md#standalone-download-and-hashes), extract it into a **separate folder**, and point `--root` or `MODAVD_ROOT` at the package root. Do not overwrite files inside the full package.

## Relationship to ModAVD

The manager and the full ModAVD package have independent releases. The Windows package includes `ModAVD.exe` and `tools\modavd.exe` and may reuse a manager version across releases. The manager home page shows the package version for the selected root. `modavd version --json` reports the running manager version. A standalone manager release does not trigger a full package update.

## Documentation

- Unified index: [All documentation](docs/en/README.md)
- Everyday use: [Graphical manager](docs/en/manager.md) · [Instance settings](docs/en/instances.md) · [Downloads, updates and components](docs/en/maintenance.md)
- Automation & troubleshooting: [CLI reference](docs/en/cli.md) · [MCP server](docs/en/mcp.md) · [Advanced settings and post-boot tuning](docs/en/advanced.md)
- Platforms & development: [Linux x64 guide](docs/en/linux.md) · [Development guide](docs/en/development.md)

ModAVD docs site: [The manager](https://modavd.github.io/en/guide/manager) · [The CLI](https://modavd.github.io/en/reference/cli) · [Development: the manager and the CLI](https://modavd.github.io/en/develop/manager) · [Platform plans](https://github.com/ModAVD/ModAVD/issues/27)

## Contributing

- File bugs and feature requests in [ModAVD Issues](https://github.com/ModAVD/ModAVD/issues) under "Manager and CLI"; this repository accepts pull requests only.
- Open an issue to discuss design before coding. See the [development guide](docs/en/development.md) for layout, builds, tests and contribution rules.

## License

- Licensed under the GNU Affero General Public License v3.0 or later (`AGPL-3.0-or-later`); see [LICENSE](LICENSE). Copyright 2026 qiyinxi.
- If you distribute this program (modified or not), or make a modified version available over a network, you must provide corresponding source under the same license. Programs that merely call `modavd.exe`, the MCP server or the local manager API are unaffected.
- Exceptions and third-party notices are listed in [NOTICE](NOTICE):
  - Windows time-zone mappings come from Unicode CLDR 49 (`Unicode-3.0`).
  - Program icons (`cmd/modavd-gui/modavd.ico`, `cmd/modavd-gui/rsrc_windows_amd64.syso`, and images under `internal/ui/web/assets/`) belong to ModAVD and are outside this repository's code license.
  - `internal/avd/testdata/instances_ref.py` is copied from AUTO-MAS (`AGPL-3.0-or-later`), runs only in tests, and is not compiled into the binaries.
  - The Components puzzle icon (`internal/ui/web/js/dom.js`) is Puzzle Piece 20 Regular from Microsoft Fluent UI System Icons (`MIT`).
  - Built binaries include the Go standard library and runtime (`BSD-3-Clause`), `go-toml` (`MIT`) and other dependencies.
