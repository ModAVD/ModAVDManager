# 开发指南

**简体中文** | [English](../en/development.md) · [返回首页](../../README.md) · [文档目录](README.md)

本指南面向 ModAVDManager 贡献者。日常使用请查看[文档目录](README.md)，通用维护约定见仓库根目录的 [AGENTS.md](../../AGENTS.md)。

## 代码结构

### 可执行入口

| 产物 | 入口源码 | 职责 |
| --- | --- | --- |
| `modavd.exe` / `modavd` | `main.go`、`internal/cli` | 命令行工具与 stdio MCP 服务（无图形依赖）。 |
| `ModAVD.exe` / `modavd-gui` | `cmd/modavd-gui`、`internal/ui` | 图形管理器（本地 HTTP 服务与各平台窗口封装）。Windows 上给出命令时改走 `internal/cli`。 |
| `modavd-proxyd`（客体） | `cmd/modavd-proxyd` | 按应用代理客体侧 Linux 守护进程，构建时嵌入宿主二进制。 |
| `modavd-preinit`（客体） | `cmd/modavd-preinit` | 安卓 17 开机时最先跑的小程序，省掉第一阶段 init 的两秒空等，并启动不经 adb 的关机通道，同一个程序还负责写入 adb 授权、清掉 Digitalis 没开完机的标记和启动开机后的脚本（`internal/guestctl`）；`build.ps1` 构建时嵌入，放进带 KernelSU 的 ramdisk。 |

### 主要内部包（`internal/`）

| 分层 | 从这里看起 | 职责 |
| --- | --- | --- |
| 根目录与实例模型 | `root`、`avd`、`engine` | 根目录布局、`mas-avd.json`、端口与平台定义、引擎规格（`classic`/`next`）、实例文件增删改（逐字节兼容 AUTO-MAS）。 |
| 运行时与控制 | `emu`、`adb`、`errs` | 开关机、状态机、调优、磁盘管理、错误码与退出码。版本与协议号在 `buildinfo`。 |
| 平台抽象 | `host`、`hostdns`、`uiwindow` | 进程、端口、文件锁、脱离进程树启动、加密等。各平台的实现在 `win`、`macos`、`linux`、`posix`；`hostdns` 检查电脑自带的 DNS；`uiwindow` 是 Windows 上的 Wails 窗口子进程。 |
| 客体补丁与脚本 | `guest`、`guestpatch` | 客体脚本（`internal/guest/scripts/*.sh` 须与 AUTO-MAS `res/avd/guest/` 同步）和客体库补丁。 |
| 功能与扩展 | `instsettings`、`keymap`、`gamesource`、`phone` | `modavd.toml` 解析、按键方案、模拟器导入来源、手机访问。 |
| 网络与维护 | `download`、`components`、`update`、`report` | 分片/断点续传下载、Google 组件、整包更新与交接、配置摘要与问题包。 |
| 接口 | `cli`、`mcp`、`ui`、`i18n` | CLI 调度、MCP 服务、HTTP API 与嵌入式前端（`internal/ui/web/`）、翻译表。 |

其余的包用 `go doc ./internal/<包名>` 看包注释。

有些功能分在两处：`internal/` 下的 `playstore`、`regional`、`appproxy`、`bosskey`、`diagnostics`、`kernelsu` 放这项功能自己的规则、数据和格式；在实例上检查和执行的部分在 `internal/emu/`，前三个同名，老板键在 `window`，诊断在 `diag`，KernelSU 在 `ksu`。`internal/appproxy` 还包含在实例里运行的代理守护进程（`cmd/modavd-proxyd` 调用它），`internal/emu/appproxy` 保存设置、把它推进实例、查询状态。

`internal/tools/` 不是一个包，下面每个子目录是一个构建或测试用的小程序。`testutil` 是测试共用的辅助代码。

维护 `internal/emu` 时，先查[功能包索引](../../internal/emu/README.md)和[根包入口](../../internal/emu/ROOT_FILES.md)。可独立验证的行为和测试放在对应功能包，Manager 负责实例、锁和跨包调用。新增或移动文件后按[目录维护流程](../../.AGENT/skills/maintain-emu-layout/SKILL.md)核对索引和依赖。

## 构建

### Windows x64（`build.ps1`）

要求 Go `1.26.5`（须与 `go.mod` 的 `toolchain` 行完全一致）和 PowerShell 7（`pwsh`）：

```powershell
pwsh -NoProfile -File build.ps1          # 输出 out\ModAVD.exe、out\tools\modavd.exe
pwsh -NoProfile -File build.ps1 -Test    # 构建前先运行 go vet 和 go test
pwsh -NoProfile -File build.ps1 -Out <目录> -Go <go1.26.5 的 go.exe>
```

- **工具链校验**：依次取 `-Go`、`MODAVD_GO`、`PATH` 中的 `go`，版本不符直接报错。
- **可复现构建**：启用 `-trimpath -buildvcs=false`，不使用 `-ldflags -X` 注入版本号（版本号硬编码于 `internal/buildinfo/buildinfo.go`）；先 `go mod download && go mod verify`，再在 `GOPROXY=off` 下构建。
- **符号与版本资源**：宿主 exe 不加 `-s -w`（降低杀毒误报），图标、清单与版本信息来自已提交的 `rsrc_windows_amd64.syso`（根目录与 `cmd/modavd-gui/` 各一份）。修改 `internal/buildinfo` 版本号、图标或清单后，须执行 `go generate ./cmd/modavd-gui` 并提交两份 `.syso`。
- **行尾规范**：`.gitattributes` 强制文本文件使用 LF，确保 `go:embed` 字节一致。
- **核心依赖**：`github.com/pelletier/go-toml/v2`、`github.com/wailsapp/wails/v3`、`golang.org/x/sys`（见 `go.mod` / `go.sum`）。Wails v3 单独升级，不并入月度常规依赖更新。
- **管理器发版**：发版时只在临时副本写入 tag 版本并重建 Windows 资源，见[管理器组件发版](../component-release.md)。

### Linux x64（`build.sh`）

两个程序都用 `CGO_ENABLED=0` 构建，不需要 C 编译器和图形库（默认输出 `out/linux-x64/`，可用 `OUT_DIR` 覆盖）：

```sh
./build.sh      # 同时构建 cli 与 gui
./build.sh cli  # out/linux-x64/modavd
./build.sh gui  # out/linux-x64/modavd-gui
```

Linux 和 macOS 只发布后端（命令行、HTTP API、MCP）和在浏览器里打开的管理页面，桌面界面由社区提供：Linux 用 [FlutterUI](https://github.com/ModAVD/ModAVD-FlutterUI)，macOS 用 [ModAVD-Mac-UI](https://github.com/ModAVD/ModAVD-Mac-UI)。不要在本仓库里给这两个平台加原生窗口。

## 测试

### 本地基础检查

```sh
gofmt -l .
go vet ./...
go test ./...
```

交叉检查（设置 `GOOS` 时只运行 `go vet`，不运行 `go test`）：

```sh
GOOS=darwin GOARCH=arm64 go vet ./...
GOOS=linux GOARCH=amd64 go vet ./...
```

在 Git 工作区里，用 Node 24 复现 CI 的分组和 VM 参数。第一条命令运行 Windows 的页面测试，第二条运行 Ubuntu 的新建与取消测试。

```sh
node scripts/ci_ui.mjs checks
node scripts/ci_ui.mjs create-cancel
```

新增或移动入口时，先把文件加入 Git，再同步更新 [分组清单](../../scripts/ci_ui.mjs)。两个作业都会核对 Git 跟踪的 `scripts/test_*.mjs` 和 `tests/ui/test_*.mjs`。每个入口必须恰好出现一次，分组不能为空。

修改 `internal/ui/web/` 或手机页面 `internal/ui/phone/web/` 的脚本后，请在本地运行对应的 Node 测试：

```sh
node --experimental-vm-modules --test scripts/test_*.mjs
```

在 Windows 上用 [tests/guards/](../../tests/guards/) 检查下载和分辨率的回归测试能否发现错误。前两条 Python 命令先跑原始测试，再用 Go 的 `-overlay` 逐项模拟错误，不改工作区源码。最后一条离线检查分辨率测试结果的判定，无需 Go。

```powershell
$out = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString("N"))
python -B -I -X utf8 tests/guards/test_download_guards.py --out "$out/download.json"
python -B -I -X utf8 tests/guards/test_resolution_guards.py --out "$out/resolution.json"
python -B -I -X utf8 tests/guards/test_resolution_guard_results.py
```

Windows 上的磁盘整理验证入口在 [tests/verify/](../../tests/verify/)。[磁盘整理契约](../protocols/COMPACT.md)列出了真实镜像验证和离线测试的命令。

### 可选测试环境变量

所有测试须使用临时根目录，切勿读取或修改生产根目录及真实用户数据。

| 变量 | 用途 |
| --- | --- |
| `MODAVD_TEST_TMP` | 指定测试临时目录（按包分子目录）。 |
| `MODAVD_TEST_PYTHON` | 用于 AUTO-MAS 逐字节对照测试的 Python 3（默认取 `PATH`）。 |
| `MODAVD_TEST_IME_APK_DIR` | 包含 `modavd-ime.apk`、`modavd-ime-testapp.apk` 的目录。 |
| `MODAVD_TEST_QEMU_IMG` | 实例备份往返测试使用的 `qemu-img`，同目录下须有 `qemu-io`（默认取 `PATH`）。 |
| `MODAVD_TEST_LIVE` | 设 `1` 才运行接触本机运行中模拟器/ADB 的测试（日常勿设）。 |
| `MODAVD_TEST_METADATA` / `MODAVD_TEST_SDK` | 指向测试用 `mas-avd.json` / 含 `adb` 的 SDK 目录。 |
| `MODAVD_TEST_VKLIBS` / `MODAVD_TEST_NDKLIBS` / `MODAVD_TEST_HMLIBS` | 分别用于 Vulkan、ARM 转译层、图形库补丁的逐字节对照测试。 |

### CI

除了上面的基础检查，提交前再跑：

```sh
python -B -I -X utf8 scripts/privacy.py .
```

改了 Go 代码还要跑 `archcheck`，CI 会跑，普通的 `go test ./...` 不包含它：

```sh
go test -count=1 -tags=archcheck ./scripts/archcheck -args "-targets=linux,windows,darwin-nocgo"
```

它查包之间的引用，也按次数核对平台判断等例外，见[引擎依赖检查](../../scripts/archcheck/README.md)。CI 的完整步骤见 [ci.yml](../../.github/workflows/ci.yml)，PR 的 macOS 原生测试和三个平台的打包预演在 [release.yml](../../.github/workflows/release.yml)。只改 `*.md` 和 `changelog.d/` 的 PR 不跑 Go 和 Node 测试，合并队列里会跑。所以改了 `internal/emu` 的 `README.md`、`ROOT_FILES.md`，先在本地跑 `go test ./scripts/archcheck -run TestEmuLayout`；改了 `internal/ui/API.md`、`API.en.md`，先跑 `go test ./internal/ui ./cmd/modavd-gui -run "TestAPIDoc|TestStateFileKeepsItsFormat"`。

### 升级 Wails 后核对

Wails v3 单独开 PR 升级。升级后在 Windows 上运行构建出的 `ModAVD.exe`，逐项核对：

- **WebView2 版本**：新版 Wails 要求的最低运行时版本变了，就改 `internal/ui/window.go` 的 `minimumWebView2Version`。运行时版本不够或设置了 `MODAVD_UI_WINDOW=edge` 时打开 Edge 应用窗口，没有 Edge 时打开默认浏览器。
- **窗口类名**：管理器按 `WailsWebviewWindow` 查找自己的窗口。Wails 改了默认类名时，同步改 `wailsWindowClass`，并确认托盘能隐藏和唤回窗口。
- **标题栏**：拖动、最小化、最大化、还原和关闭正常，最大化按钮的图标随状态变化。浅色、深色和跟随系统切换后，页面加载前的窗口背景也是对应的颜色。
- **缩放**：在 100% 和 150% 缩放的屏幕之间移动窗口，文字清晰，按钮的点击位置准确。
- **文件和链接**：导入和导出实例的文件选择框能打开，页面里的外部链接用默认浏览器打开。
- **托盘**：关闭窗口后程序留在托盘。左键单击显示窗口，双击切换显示和隐藏，右键菜单的「打开管理器」和「退出」可用。
- **老板键**：能隐藏和恢复实例窗口。从托盘退出后，被隐藏的实例窗口恢复显示。
- **更新交接**：从「设置」更新整包后，旧窗口关闭，新管理器自动打开。
- **退出**：结束管理器主进程后，窗口随之关闭，不残留 WebView2 进程。

### 客体验收与助手重建

分辨率和区域设置验收都依赖 Python 断言，运行时请勿使用 `-O` 或 `-OO`。可离线运行 `python -B -I -X utf8 scripts/test_guest_isolation.py` 检查隔离条件。

- **分辨率客体验收**用 `python scripts/test_resolution_guest.py --root <独立测试根> --legacy-cli <旧版 CLI> --out <报告路径>`。使用没有实例、含独立 SDK 副本的 Windows 测试根。在 `mas-avd.json` 里设置独立的 `portBase`、`adbServerPort` 和 `scriptAdbServerPort`，并将 `shareDefaultAdbServer` 设为布尔值 `false`。
- **区域设置客体验收**：`python scripts/test_regional_guest.py --root <独立测试根> --legacy-cli <旧版 CLI> --lock <锁文件>`（须配置独立 `portBase: 34100`、`adbServerPort: 34198`、`scriptAdbServerPort: 34199`、`shareDefaultAdbServer: false`）。
- **应用保活客体验收**：将 `scripts/test_app_keepalive_guest.sh` 推至 Android 14 测试实例，运行 `sh test_app_keepalive_guest.sh /data/local/tmp/modavd-app-keepalive.sh`（约 70 秒）。
- **区域助手 DEX**：源码附带编译好的 DEX，普通构建无需 Java/Android SDK；修改 `internal/guest/regional/Regional.java` 后运行 `python internal/guest/regional/generate.py --r8 <r8-8.3.37.jar> --check`。
- **CLDR 时区表**：使用 `python internal/regional/generate.py <windowsZones.xml>` 从固定版本重建。

## 国际化

代码内用户可见文本一律使用中文原文作为翻译键。增改中文字符串后：

```sh
go test ./internal/i18n -run TestCatalog -update
```

然后补充 `internal/i18n/locales/en/` 中新增的空翻译（`TestCatalog` 会检查漏译、过期键、占位符匹配及未包入 `t()` 的页面中文）。机读输出（`--json`、MCP、错误码）与日志/问题包保持中文不变。详见[翻译指南](../i18n.md)和[术语对照表](../i18n.md#terms)。

## 报错怎么写

用一句中性、书面的表述说明出了什么事，保留关键数值。例如「显卡驱动过旧（当前 526.47），需要更新到 553.35 或以上」。原因不明就写「没能识别原因」，不要猜测。面向普通用户，正文避开 qemu-img、WHPX、adb、stderr、退出码、pid、overlay 等术语。必须提到 Windows 功能时，照抄系统显示的名称。

建议只写用户能做的一步，说明点哪里。无法解决时直说限制，再给可行的绕行方法。不要写「请联系管理员」等空话，不道歉，不用感叹号。

```go
return errs.Newf(errs.LaunchFailed, "ModAVD 实例 %d 的模拟器启动后意外退出，没能识别原因", i).
    WithOutput(output)
```

日志、命令输出和退出码放入 `WithOutput`，建议用 `WithAdvice`。用 `errs.Wrap(code, err, message)` 保留原因，不要再复制输出。`errs.OutputOf(err)` 按外层到内层、并列从左到右取非空输出，用换行连接。`Error()` 不带原文，写诊断日志用 `errs.LogText(err)`。`internal/errs/output_guard_test.go` 会检查报错正文中是否直接拼入了原始输出，所有调用都要通过检查。

## 贡献规范

- **Issue 与 PR**：问题和建议统一提交至 [ModAVD Issues](https://github.com/ModAVD/ModAVD/issues)（选「管理器和命令行」）；本仓库仅接收 PR。改动前请先开 issue 讨论。
- **变更日志片段**：用户可见改动须在同 PR 新增 `changelog.d/<名称>.<feat|fix|change|remove>.md`，两行格式（第一行中文，第二行英文）。
- **双语文档同步**：所有 `X.md` / `X.en.md` 以及 `docs/zh/` 与 `docs/en/` 下的同名文件须逐节对应，同 PR 同步更新。
- **契约兼容**：`--json`、退出码与 MCP schema 为对外契约；可自由新增字段，若删改含义须同步递增 `internal/buildinfo` 的 `Protocol`。
- **共享隐私脚本**：`scripts/privacy.py` 须与 ModAVD 主仓库逐字节一致（先在主仓库修改）；仅 `scripts/privacy-allowlist.json` 归属本仓库。
- **署名与规范**：建议使用 GitHub noreply 邮箱提交；其余约定见 ModAVD 主仓库 [CONTRIBUTING.md](https://github.com/ModAVD/ModAVD/blob/main/CONTRIBUTING.md) 与文档站[开发：管理器和命令行](https://modavd.github.io/develop/manager)。
