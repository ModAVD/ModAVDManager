# ModAVDManager

[简体中文](README.md) | **English**

<!-- README.md and README.en.md match section by section: if you change one, change the other in the same PR. -->

ModAVDManager is the manager repository for the [ModAVD](https://github.com/ModAVD/ModAVD) Android emulator. It provides a graphical manager, a CLI and an MCP server to check your host, manage instances, install apps, view the screen and logs, and integrate with scripts, [AUTO-MAS](https://github.com/AUTO-MAS-Project/AUTO-MAS) and AI assistants.

## Core components

| Component | Binary (Windows / Linux) | Purpose |
| --- | --- | --- |
| Graphical manager | `ModAVD.exe` / `modavd-gui` | Day-to-day management: instance cards, start/stop, display and performance settings, screen viewer, logs, component checks, problem reports and updates. |
| Command-line tool | `tools\modavd.exe` / `modavd` | Scripting and advanced control: full instance lifecycle, disk maintenance, per-app proxy, component fetching, diagnostics and machine-readable JSON output. |
| MCP server | `modavd mcp` | Stdio-based Model Context Protocol server for AI assistants such as Claude Code to inspect and operate instances. |

`cmd/modavd-proxyd/` is the guest-side Linux helper embedded in host executables to power the [per-app proxy](docs/en/instances.md#per-app-proxy).

## Platform support

| Platform | Status | Manager window | Entry point & notes |
| --- | --- | --- | --- |
| Windows x64 | Primary | Wails native window → Edge app window → default browser | Extract the [full ModAVD package](https://github.com/ModAVD/ModAVD/releases) and double-click `ModAVD.exe`. Creates Android 17 instances. Existing [Android 14 instances](https://modavd.github.io/en/archive/) keep working. |
| Apple Silicon macOS | In development | Default browser (optional `--chrome-window`) | No full ModAVD package to download yet. Assemble one yourself with ModAVD's [assembly instructions](https://github.com/ModAVD/ModAVD/blob/main/docs/macos/NextHeadless.en.md). Android 17 Next (`arm64-v8a`) only. See the [macOS guide](docs/en/macos.md). |
| Linux x64 | Experimental | Default browser, or FlutterUI when the full package includes it | Android 17 Next only. See the [Linux x64 guide](docs/en/linux.md) for the SDK, KVM and optional instance window. |

Linux and macOS ship only the back end (CLI, HTTP API, MCP) and the manager page, which opens in the browser. Desktop front ends come from the community: [FlutterUI](https://github.com/ModAVD/ModAVD-FlutterUI) for Linux and [ModAVD-Mac-UI](https://github.com/ModAVD/ModAVD-Mac-UI) for macOS.

## Quick start

### Graphical manager

- **Windows x64**: Extract the [full ModAVD package](https://github.com/ModAVD/ModAVD/releases) and double-click `ModAVD.exe`. On first use, open **Components** in the top bar to [fetch Google components](docs/en/maintenance.md#fetching-the-google-components) before creating an instance.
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
- Platforms & development: [Linux x64 guide](docs/en/linux.md) · [macOS guide](docs/en/macos.md) · [Development guide](docs/en/development.md)

Step-by-step instructions for the graphical interface are on the ModAVD docs site: [The manager](https://modavd.github.io/en/guide/manager). For progress on each platform, see the [platform plans](https://github.com/ModAVD/ModAVD/issues/27).

## Contributing

- File bugs and feature requests in [ModAVD Issues](https://github.com/ModAVD/ModAVD/issues) under "Manager and CLI"; this repository accepts pull requests only.
- Open an issue to discuss design before coding. See the [development guide](docs/en/development.md) for layout, builds, tests and contribution rules.

## License

The code is licensed under `AGPL-3.0-or-later`; see [LICENSE](LICENSE). Icons and third-party content are covered in [NOTICE](NOTICE).
