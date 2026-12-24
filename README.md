# ModAVDManager

**简体中文** | [English](README.en.md)

<!-- README.md 和 README.en.md 逐节对应：改了其中一份，请在同一个 PR 里把另一份也改了。 -->

ModAVDManager 是 [ModAVD](https://github.com/ModAVD/ModAVD) 安卓模拟器的管理器仓库，提供图形管理器、命令行工具和 MCP 服务，用于检查运行环境、管理实例、安装应用、查看画面与日志，以及对接脚本、[AUTO-MAS](https://github.com/AUTO-MAS-Project/AUTO-MAS) 和 AI 助手。

> [!NOTE]
> 本仓库文档跟随当前源码，可能包含尚未发布的功能。使用已发布版本时，请以对应 [Release 说明](https://github.com/ModAVD/ModAVDManager/releases) 为准。

## 核心组件

| 组件 | 程序（Windows / Linux） | 用途 |
| --- | --- | --- |
| 图形管理器 | `ModAVD.exe` / `modavd-gui` | 面向日常使用：实例卡片、开关机、显示与性能设置、画面查看、日志、组件检查、问题包导出和更新。 |
| 命令行工具 | `tools\modavd.exe` / `modavd` | 面向脚本与高级操作：完整实例管理、磁盘维护、按应用代理、执行桥、组件下载、诊断收集与机读 JSON 输出。 |
| MCP 服务 | `modavd mcp` | 基于 stdio 的 Model Context Protocol 服务，供 Claude Code 等 AI 助手查询和操作实例。 |

`cmd/modavd-proxyd/` 为客体侧 Linux 程序，构建时嵌入宿主可执行文件，用于实现[按应用走代理](docs/zh/instances.md#按应用走代理)。

## 平台支持

| 平台 | 支持状态 | 管理器窗口 | 入口与说明 |
| --- | --- | --- | --- |
| Windows x64 | 主力平台 | Wails 原生窗口 → Edge 应用窗口 → 默认浏览器 | 下载 [ModAVD 整包](https://github.com/ModAVD/ModAVD/releases)，解压后双击根目录 `ModAVD.exe`。支持新引擎（Android 17）和已有经典引擎（Android 14）实例。 |
| Apple Silicon macOS | 原生构建 | 默认浏览器（可选 `--chrome-window`） | 打开包根目录中的 `ModAVD.app`。仅支持 Android 17 Next（`arm64-v8a`），默认无头启动实例。 |
| Linux x64 | 实验性 | GTK 桌面窗口或系统浏览器 | 仅支持 Android 17 Next。按 [Linux x64 指南](docs/zh/linux.md) 准备 SDK、KVM 和可选的实例窗口。 |

## 快速开始

### 图形管理器

- **Windows x64**：解压 [ModAVD 整包](https://github.com/ModAVD/ModAVD/releases) 后双击 `ModAVD.exe`。首次使用先在顶栏「组件」中[补全 Google 组件](docs/zh/maintenance.md#补全-google-组件)，再创建实例。
- **macOS (arm64)**：打开包根目录的 `ModAVD.app`（见 [macOS 说明](docs/zh/manager.md#macos)）。
- **Linux x64**：按 [Linux x64 指南](docs/zh/linux.md) 下载或构建管理器，运行 `./modavd-gui --root <根目录>`。

### 命令行

在 Windows 整包根目录（包含 `mas-avd.json`、`sdk\` 和 `avd\` 的目录）打开 PowerShell：

```powershell
.\tools\modavd.exe check
.\tools\modavd.exe list
.\tools\modavd.exe help start
```

### 使用独立管理器包

已有 ModAVD 整包、只想试用其他版本的管理器时，请[下载并核对独立包](docs/zh/maintenance.md#单独下载与哈希)，解压到**独立目录**，并通过 `--root` 或环境变量 `MODAVD_ROOT` 指向整包根目录。不要覆盖整包内的文件。

## 与 ModAVD 整包的关系

管理器和 ModAVD 整包独立发版。Windows 整包已包含 `ModAVD.exe` 和 `tools\modavd.exe`，连续几版整包可以使用同一版管理器。管理器主页显示所选根目录的整包版本，`modavd version --json` 显示运行中的管理器版本。更新整包不会因管理器单独发版而触发。

## 文档导航

- 统一索引：[全部文档](docs/zh/README.md)
- 日常使用：[图形管理器](docs/zh/manager.md) · [实例设置](docs/zh/instances.md) · [下载、更新和组件](docs/zh/maintenance.md)
- 自动化与排障：[命令行参考](docs/zh/cli.md) · [MCP 服务](docs/zh/mcp.md) · [高级设置和开机调优](docs/zh/advanced.md)
- 平台与开发：[Linux x64 指南](docs/zh/linux.md) · [开发指南](docs/zh/development.md)

上游文档站：[管理器](https://modavd.github.io/guide/manager) · [命令行](https://modavd.github.io/reference/cli) · [开发：管理器和命令行](https://modavd.github.io/develop/manager) · [平台计划](https://github.com/ModAVD/ModAVD/issues/27)

## 参与贡献

- 问题反馈与功能建议请提交至 ModAVD 主仓库的 [Issues](https://github.com/ModAVD/ModAVD/issues)（选择「管理器和命令行」）；本仓库仅接收 Pull Request。
- 开发前请先开 issue 讨论方案。代码结构、构建、测试和提交约定见[开发指南](docs/zh/development.md)。

## 许可证

- 代码按 GNU Affero General Public License v3.0 或更新版本（`AGPL-3.0-or-later`）发布，见 [LICENSE](LICENSE)。Copyright 2026 qiyinxi。
- 分发本程序（无论是否修改），或将修改版本通过网络提供给他人使用，均须按相同许可证提供对应源码。仅调用 `modavd.exe`、MCP 服务或管理器本地接口的其他程序不受影响。
- 例外与第三方声明见 [NOTICE](NOTICE)：
  - Windows 时区映射表源自 Unicode CLDR 49（`Unicode-3.0`）。
  - 程序图标（`cmd/modavd-gui/modavd.ico`、`cmd/modavd-gui/rsrc_windows_amd64.syso`、`internal/ui/web/assets/` 下的图片）属于 ModAVD，不在本仓库代码许可范围内。
  - `internal/avd/testdata/instances_ref.py` 复制自 AUTO-MAS（`AGPL-3.0-or-later`），仅用于测试且不编入二进制文件。
  - 顶栏「组件」入口的拼图图标（`internal/ui/web/js/dom.js`）来自 Microsoft Fluent UI System Icons（Puzzle Piece 20 Regular，`MIT`）。
  - 构建产物包含 Go 标准库与运行时（`BSD-3-Clause`）及 `go-toml`（`MIT`）等依赖。
