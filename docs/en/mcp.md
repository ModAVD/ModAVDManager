# MCP server

[简体中文](../zh/mcp.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

`modavd mcp` exposes a Model Context Protocol (MCP) server over stdio so AI assistants can inspect and operate instances within a single ModAVD root folder.

## Starting the server

The examples below assume the Windows package lives at `D:\ModAVD` (with a standalone download, use its `tools\modavd.exe` while keeping `--root` aimed at the full package; on Linux use `./modavd`).

```powershell
D:\ModAVD\tools\modavd.exe mcp --root D:\ModAVD
```

- **Program**: Only `modavd` starts the server; `ModAVD.exe` does not provide MCP.
- **Fixed root**: The root folder is set at startup via `--root` (or `MODAVD_ROOT`) and is **not** a tool argument, preventing clients from addressing another root.
- **Protocol versions**: One process serves both stateless `2026-07-28` (`server/discover`) and handshake-based `2025-11-25` / `2025-06-18` (`initialize`).
- **Logging**: Diagnostics go to stderr only; stdout carries MCP messages exclusively.

## Configuring clients

### Claude Code (CLI)

In PowerShell, quote `--` so it is passed through to Claude Code:

```powershell
claude mcp add --transport stdio --scope user modavd '--' D:\ModAVD\tools\modavd.exe mcp --root D:\ModAVD
```

### Project `.mcp.json`

```json
{
  "mcpServers": {
    "modavd": {
      "command": "D:\\ModAVD\\tools\\modavd.exe",
      "args": ["mcp", "--root", "D:\\ModAVD"]
    }
  }
}
```

Linux example:

```json
{
  "mcpServers": {
    "modavd": {
      "command": "/path/to/modavd",
      "args": ["mcp", "--root", "/path/to/root"]
    }
  }
}
```

## Tool catalog

For `create_instance` or `update_instance`, pass either `resolution` (1080 or 720) or both `width` and `height`. For example, `{"index":0,"width":1600,"height":900,"orientation":"portrait"}` sets a [custom canvas](instances.md) that rotates at the next boot.

All tools reject unknown arguments (`additionalProperties: false`). Tools marked **destructive** modify or delete state.

The server offers only the tools and arguments that work on the current platform. The tables below describe Windows:

- **Linux**: no `set_window_visible`, `trim_disk`, `compact_disk`, `get_app_proxy` or `set_app_proxy`. If there was no graphical desktop (`DISPLAY` empty) when the server started, `start_instance` has no `window` either.
- **macOS**: no `trim_disk`, `compact_disk`, `get_app_proxy` or `set_app_proxy`, and no `force` for `stop_instance`. `set_window_visible` and the `window` argument of `start_instance` are there only if NextDisplay was [bound](macos.md#standalone-window) when the server started.
- **Arguments missing on both**: `data_encryption` of `create_instance`, and `data_partition_gb`, `data_disk_auto` and `app_keepalive` of `update_instance`.

A call with a tool or an argument that is not listed is answered by the operation itself: a default such as `force=false` changes nothing, and an operation that the platform does not support returns `unsupported`.

### Inspection and checks

| Tool | Safety | Arguments | Description |
| --- | --- | --- | --- |
| `list_instances` | Read-only | None | Lists all instances with status, ADB address, ports, diagnostic flags and next-boot config. Only this tool exposes diagnostic fields. |
| `get_instance` | Read-only | `index` (required) | Details for one instance, including screenshot shared memory and settings. |
| `check_host` | Read-only | `memory_mb` (ignored, legacy), `refresh` (bool) | Runs host pre-boot checks. `refresh=true` bypasses caches for acceleration and Vulkan checks. |

### Instance lifecycle

| Tool | Safety | Arguments | Description |
| --- | --- | --- | --- |
| `create_instance` | Mutating | `title`, `index`, `engine`, `memory_mb`, `cpu`, `data_partition_gb`, `data_encryption` (`encrypted` or `none`), `fps`, `resolution`, `dpi`, `orientation` | Creates, initializes and shuts down a new instance (sends progress notifications). Only `next` (default) is available for new instances. Windows new-engine Google Play instances leave `/data` unencrypted by default. Set `data_encryption: "encrypted"` at creation to encrypt it; this cannot be changed later. See [Instance settings](instances.md). |
| `update_instance` | Destructive | `index` (required) plus at least one of `title`, `memory_mb`, `cpu`, `fps`, `resolution`, `dpi`, `orientation`, `data_partition_gb`, `data_disk_auto`, `sound`, `app_keepalive` | Updates settings for the next boot. `data_disk_auto` and `data_partition_gb` are mutually exclusive. No diagnostic switch. |
| `delete_instance` | Destructive | `index` (required), `confirm: true` (required) | Permanently deletes a stopped instance and its data disk. Marked `anthropic/requiresUserInteraction: true`. |
| `start_instance` | Mutating | `index` (required), `window` (bool), `timeout_s` (1–3600, default 300), `launch` (package or `package/Activity`) | Boots and waits until ready (sends progress notifications). Omitting `window` boots headless or adopts a running instance as-is. App launch failure is reported in `app`, not as a tool error. |
| `stop_instance` | Destructive | `index` (required), `force` (bool), `cancel_create` (bool) | Shuts down safely (sync first). Creating instances return `busy` unless `cancel_create=true`. |

### Interaction and apps

| Tool | Safety | Arguments | Description |
| --- | --- | --- | --- |
| `set_window_visible` | Mutating | `index` (required), `visible` (required bool) | Shows or hides an instance window. Headless Classic instances have none; on Next, showing starts the window program if needed. |
| `shell` | Destructive | `index` (required), `command` (required), `timeout_s` (default 30) | Runs one guest `adb shell` command and returns exit code and merged output. Non-zero guest exit codes are not tool errors. |
| `install_apk` | Mutating | `index` (required), `apk_path` (required absolute host path) | Runs `adb install -r`. Relative paths are rejected. |

### Disk management

| Tool | Safety | Arguments | Description |
| --- | --- | --- | --- |
| `disk_info` | Read-only | `index` (required) | Reports logical size and host usage; adds allocated and reclaimable estimates when stopped and locked. |
| `trim_disk` | Mutating | `index` (required) | Triggers `FITRIM` on a running instance. **Success only means the request returned**, not that guest maintenance finished. |
| `compact_disk` | Destructive | `index` (required) | Compacts a stopped, snapshot-free data disk. Skips rewriting when estimated savings are below `max(16 MiB, 1% of host usage)`. See [Disk management](cli.md#disk-management). |

### Per-app proxy

| Tool | Safety | Arguments | Description |
| --- | --- | --- | --- |
| `get_app_proxy` | Read-only | `index` (required) | Returns per-app proxy configuration and live guest status when running. |
| `set_app_proxy` | Mutating | `index` (required) plus at least one of `enabled`, `server`, `apps`, `add_apps`, `remove_apps` | Updates per-app proxy (immediate when running, next boot when stopped). Pass `server: ""` to clear the address. See [Per-app proxy](instances.md#per-app-proxy). |

## Behavior and limitations

- **Detached emulator lifecycle**: Emulators started via MCP run outside the MCP process tree and keep running if the AI client exits or is killed.
- **Timeouts and cancellation**: Reaching `timeout_s` or canceling `start_instance` only stops waiting; rerun `start_instance` to adopt and finish setup. Disconnecting during `create_instance` marks it failed; recover with CLI `modavd create --resume N`.
- **Unattended deletion**: Because `delete_instance` carries `anthropic/requiresUserInteraction`, Claude Code's non-interactive `-p` mode blocks it. Use CLI `modavd delete <i> --yes` for unattended scripts.
- **Error details**: When a tool returns `isError`, an `error.details: {…}` JSON line is appended, matching the CLI `--json` structure. When present, raw output comes last in a separate 详细信息 (Details) section.
- **Diagnostics toggle excluded**: Disabling diagnostic mode deletes logs, so toggling is restricted to the graphical manager and CLI.
- **Progress notifications**: With a `progressToken`, `create_instance` and `start_instance` emit strictly increasing `notifications/progress` events.
- **Updates**: `modavd update install` stops any `modavd mcp` process serving the same root so the next call launches the updated binary.
