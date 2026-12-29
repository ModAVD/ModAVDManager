# ModAVDManager documentation

[简体中文](../zh/README.md) | **English** · [Back to README](../../README.en.md)

Documentation is organized by task. If you are new to ModAVDManager, start with the [README](../../README.en.md).

The references for the CLI, MCP, the HTTP API and `modavd.toml`, and the build and test instructions, live in this repository and are updated in the same pull request as the code. Step-by-step instructions for the graphical interface are on the [ModAVD docs site](https://modavd.github.io/en/guide/manager).

## Getting started

- **Windows**: After extracting the full package, see [Graphical manager (Windows)](manager.md#windows) and [Fetching the Google components](maintenance.md#fetching-the-google-components).
- **macOS (Apple Silicon, in development)**: There is no full ModAVD package to download yet. [Prepare the root folder](macos.md#preparing-the-root-folder) yourself with the [macOS guide](macos.md).
- **Linux x64 (experimental)**: [Download the manager](linux.md) or [build from source](linux.md#building), then [prepare Next and the SDK](linux.md#preparing-the-root-folder-and-sdk).
- **Trying a standalone build**: Verify checksums via [standalone download and hashes](maintenance.md#standalone-download-and-hashes), then point `--root` or `MODAVD_ROOT` at the package root.

## Managing instances

- **Create, start and migrate**:
  - [CLI: instance lifecycle](cli.md#instance-lifecycle) · [Start, stop and launch apps](cli.md#starting-stopping-and-launching-apps) · [Start a game and wait for it to exit](cli.md#start)
  - [Import games from emulators or classic instances](manager.md#importing-games)
- **Configure instances**:
  - [Display: resolution, DPI and orientation](instances.md#resolution-and-dpi) · [Resource limits (Classic vs Next)](instances.md#cpu-memory-and-frame-rate)
  - [Data disk mode and capacity](instances.md#data-disk) · [Sound](instances.md#sound) · [Background app keepalive](instances.md#background-app-keepalive)
  - [Per-app proxy](instances.md#per-app-proxy) · [Language and time zone (Windows)](instances.md#language-and-time-zone-windows)
- **Windows and shortcuts**:
  - [Boss keys and system tray (Windows)](manager.md#boss-keys-and-the-system-tray)
  - [Launch options and desktop shortcuts](manager.md#local-server-and-launch-options)
- **Compatibility and add-ons**:
  - [package installer](instances.md#package-installer-next-engine) · [arm64 execution bridge and installer recovery](instances.md#arm64-execution-bridge) · [GLES 3.2 reporting (experimental)](instances.md#reporting-gles-32)
  - [Google Play Store](maintenance.md#google-play-store) · [KernelSU (experimental)](maintenance.md#kernelsu-experimental) · [App Root (Next engine)](instances.md#app-root-next-engine)

## Automation and AI assistants

- **Scripting**: [CLI reference](cli.md) · [Machine-readable output and contracts](cli.md#machine-readable-output-and-contracts) · [Exit codes and error codes](cli.md#exit-codes-and-error-codes)
- **AI assistants**: [MCP server](mcp.md) · [Client configuration](mcp.md#configuring-clients) · [Tool catalog](mcp.md#tool-catalog)
- **Local HTTP API**: [internal/ui/API.en.md](../../internal/ui/API.en.md) (for front-end or external integrations)

## Maintenance, tuning and troubleshooting

- **Downloads and updates**: [Updating ModAVD](maintenance.md#updating-modavd) · [Fetching the Google components](maintenance.md#fetching-the-google-components) · [Disk usage, trim and compaction](cli.md#disk-management)
- **Logs and diagnostics**: [Diagnostic mode](manager.md#diagnostic-mode) · [Checks and diagnostic commands](cli.md#checks-and-diagnostics) · [Processes and logs](advanced.md#processes-and-logs)
- **Advanced configuration and tuning**: [ADB and ports](advanced.md#adb-and-ports) · [Host scheduling and game optimizations](advanced.md#host-scheduling-and-game-optimizations) · [`modavd.toml` reference](advanced.md#modavdtoml) · [Environment variables](advanced.md#environment-variables)

## Development

- [Code layout](development.md#code-layout) · [Building](development.md#building) · [Testing](development.md#testing) · [Internationalization](development.md#internationalization) · [Contributing](development.md#contributing)
- Internal specifications: [Disk compaction contract](../protocols/COMPACT.md) · [Disk trim contract](../protocols/TRIM.en.md) · [macOS update package contract](../macos/MACOS.en.md) · [Translation guide](../i18n.md)
- [Manager component releases](../component-release.en.md)
