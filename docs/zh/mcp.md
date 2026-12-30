# MCP 服务

**简体中文** | [English](../en/mcp.md) · [返回首页](../../README.md) · [文档目录](README.md)

`modavd mcp` 通过标准输入/输出（stdio）提供 Model Context Protocol 服务，供 AI 助手安全地查询和操作单个 ModAVD 根目录下的实例。

## 启动服务

以下示例假设 Windows 整包解压在 `D:\ModAVD`（使用独立包时请替换可执行文件路径，`--root` 仍指向整包根目录；Linux 使用 `./modavd`）。

```powershell
D:\ModAVD\tools\modavd.exe mcp --root D:\ModAVD
```

- **程序**：只能用 `modavd` 启动，`ModAVD.exe` 不提供 MCP 服务。
- **根目录锁定**：根目录在服务启动时由 `--root`（或环境变量 `MODAVD_ROOT`）确定，**不是**工具参数，防止模型越权操作其他目录。
- **协议版本**：同一进程同时支持无状态 `2026-07-28`（`server/discover`）以及传统握手协议 `2025-11-25` 和 `2025-06-18`（`initialize`）。
- **日志输出**：所有诊断与运行日志只写入 stderr，stdout 专用于 MCP 协议消息。

## 配置客户端

### Claude Code（命令行注册）

在 PowerShell 中需给 `--` 加引号，避免被解析吞掉：

```powershell
claude mcp add --transport stdio --scope user modavd '--' D:\ModAVD\tools\modavd.exe mcp --root D:\ModAVD
```

### 项目级 `.mcp.json`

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

Linux 示例：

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

## 工具列表

`create_instance` 和 `update_instance` 可传 `resolution`（1080 或 720），或同时传 `width` 和 `height`，两种写法互斥。例如用 `{"index":0,"width":1600,"height":900,"orientation":"portrait"}` 设置[自定义宽高](instances.md)，下次启动时转为竖屏。

所有工具均拒绝未定义的额外参数（`additionalProperties: false`）。标有「破坏性」的工具会修改或删除数据。

服务只提供当前平台能用的工具和参数，下表以 Windows 为准：

- **Linux**：没有 `set_window_visible`、`trim_disk`、`compact_disk`、`get_app_proxy` 和 `set_app_proxy`。启动服务时没有图形桌面（`DISPLAY` 为空），`start_instance` 也没有 `window`。
- **macOS**：没有 `trim_disk`、`compact_disk`、`get_app_proxy` 和 `set_app_proxy`，`stop_instance` 没有 `force`。启动服务时已[绑定 NextDisplay](macos.md#独立窗口) 才有 `set_window_visible` 和 `start_instance` 的 `window`。
- **两个平台都没有的参数**：`create_instance` 的 `data_encryption`，`update_instance` 的 `data_partition_gb`、`data_disk_auto` 和 `app_keepalive`。

调用了没列出的工具或参数，由对应的操作答复：`force=false` 这类默认值不影响结果，平台不支持的操作返回 `unsupported`。

### 查询与检查

| 工具 | 性质 | 参数 | 说明 |
| --- | --- | --- | --- |
| `list_instances` | 只读 | 无 | 列出全部实例的状态、ADB 地址、端口、诊断开关与下次开机配置。仅此工具公开诊断字段。 |
| `get_instance` | 只读 | `index`（必填） | 获取单台实例详情（含截图共享内存及配置）。 |
| `check_host` | 只读 | `memory_mb`（忽略，兼容旧调用）、`refresh`（bool） | 运行开机前检查。`refresh=true` 跳过缓存重新探测加速与 Vulkan。 |

### 实例生命周期

| 工具 | 性质 | 参数 | 说明 |
| --- | --- | --- | --- |
| `create_instance` | 变更 | `title`、`index`、`engine`、`memory_mb`、`cpu`、`data_partition_gb`、`data_encryption`（`encrypted` 或 `none`）、`fps`、`resolution`、`dpi`、`orientation` | 新建并完成初始化后关机（支持进度通知）。新建仅支持 `next`（默认）。Windows 新引擎的 Google Play 实例默认不加密 `/data`，要加密就在新建时设 `data_encryption: "encrypted"`，新建后不能改。详见[实例设置](instances.md)。 |
| `update_instance` | 变更（破坏性） | `index`（必填）及 `title`、`memory_mb`、`cpu`、`fps`、`resolution`、`dpi`、`orientation`、`data_partition_gb`、`data_disk_auto`、`sound`、`app_keepalive`（至少一项） | 修改实例配置，下次开机生效。`data_disk_auto` 与 `data_partition_gb` 互斥。不提供诊断开关。 |
| `delete_instance` | 破坏性 | `index`（必填）、`confirm: true`（必填） | 永久删除已关机实例及数据盘。附带 `anthropic/requiresUserInteraction: true` 标记。 |
| `start_instance` | 变更 | `index`（必填）、`window`（bool）、`timeout_s`（1–3600，默认 300）、`launch`（包名或 `包名/Activity`） | 开机并等待就绪（含进度通知）。省略 `window` 时冷启动默认无头、已运行则按原模式接管。`launch` 打开应用失败不视为工具错误，结果在 `app` 字段。 |
| `stop_instance` | 变更（破坏性） | `index`（必填）、`force`（bool）、`cancel_create`（bool） | 安全关机（先 sync 再关机）。新建中默认报忙，需 `cancel_create=true` 才能中断。 |

### 交互与应用

| 工具 | 性质 | 参数 | 说明 |
| --- | --- | --- | --- |
| `set_window_visible` | 变更 | `index`（必填）、`visible`（必填 bool） | 显示或隐藏实例窗口。无头实例通常无窗口；新引擎显示时若尚未启动窗口程序会先启动它。 |
| `shell` | 变更（破坏性） | `index`（必填）、`command`（必填）、`timeout_s`（默认 30） | 执行客体 `adb shell` 命令并返回退出码与合并输出。客体命令非零退出不算工具错误。 |
| `install_apk` | 变更 | `index`（必填）、`apk_path`（必填绝对路径） | 调用 `adb install -r` 安装 APK。拒绝相对路径。 |

### 磁盘管理

| 工具 | 性质 | 参数 | 说明 |
| --- | --- | --- | --- |
| `disk_info` | 只读 | `index`（必填） | 查看数据盘逻辑大小与宿主占用；关机且获得锁时附带已分配与预计可回收大小。 |
| `trim_disk` | 变更 | `index`（必填） | 在在线实例触发一次 `FITRIM`。**成功仅代表已发出请求，不等待或确认客体完成**。 |
| `compact_disk` | 破坏性 | `index`（必填） | 整理已关机、无快照实例的数据盘。收益低于 `max(16 MiB, 宿主占用的 1%)` 时跳过重写。详见[磁盘命令](cli.md#磁盘管理)。 |

### 按应用代理

| 工具 | 性质 | 参数 | 说明 |
| --- | --- | --- | --- |
| `get_app_proxy` | 只读 | `index`（必填） | 查看按应用代理开关、地址、名单及在线状态。 |
| `set_app_proxy` | 变更 | `index`（必填）及 `enabled`、`server`、`apps`、`add_apps`、`remove_apps`（至少一项） | 修改按应用代理设置（在线立即生效，关机下次生效）。传 `server: ""` 可清空地址。详见[按应用走代理](instances.md#按应用走代理)。 |

## 行为与限制

- **模拟器生命周期解耦**：MCP 启动的模拟器脱离进程树，AI 客户端正常退出或进程被终止时，模拟器不会被带走。
- **超时与取消**：`start_instance` 达到 `timeout_s` 或被取消仅停止等待，模拟器会继续启动；后续再次调用 `start_instance` 可接管并补完设置。新建中途断开会导致创建失败，需使用命令行 `modavd create --resume N` 恢复。
- **无人值守删除限制**：`delete_instance` 携带 `anthropic/requiresUserInteraction` 标记，在 Claude Code 非交互模式（`-p`）下会被客户端拦截；自动化脚本应改用命令行 `modavd delete <i> --yes`。
- **错误详情格式**：工具返回 `isError` 时，会在原有错误文本后追加一行 `error.details: {…}`（JSON 字符串），与 CLI `--json` 中的 `error.details` 一致。有原始输出时，最后另起一段显示「详细信息」和原文。
- **诊断开关不可经 MCP 修改**：因关闭诊断模式会删除日志，仅限图形管理器或 CLI 执行。
- **进度通知**：客户端传入 `progressToken` 时，`create_instance` 与 `start_instance` 会发送递增的 `notifications/progress` 通知。
- **更新联动**：执行 `modavd update install` 时，会自动停止本根目录运行的 `modavd mcp` 进程，以便下次调用使用新版本。
