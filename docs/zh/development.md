# 开发指南

**简体中文** | [English](../en/development.md) · [返回首页](../../README.md) · [文档目录](README.md)

本指南面向 ModAVDManager 贡献者。日常使用请查看[文档目录](README.md)，通用维护约定见仓库根目录的 [AGENTS.md](../../AGENTS.md)。

## 代码结构

### 可执行入口

| 产物 | 入口源码 | 职责 |
| --- | --- | --- |
| `modavd.exe` / `modavd` | `main.go`、`internal/cli` | 命令行工具与 stdio MCP 服务（无图形依赖）。 |
| `ModAVD.exe` / `modavd-gui` | `cmd/modavd-gui`、`internal/ui` | 图形管理器（本地 HTTP 服务与各平台窗口封装）。 |
| `modavd-proxyd`（客体） | `cmd/modavd-proxyd` | 按应用代理客体侧 Linux 守护进程，构建时嵌入宿主二进制。 |

### 主要内部包（`internal/`）

| 分层 | 包 | 职责 |
| --- | --- | --- |
| 根目录与实例模型 | `root`、`avd`、`engine`、`jsonord` | 根目录布局、`mas-avd.json`、端口与平台定义、引擎规格（`classic`/`next`）、实例文件增删改与保序 JSON 读写（逐字节兼容 AUTO-MAS）。 |
| 运行时与控制 | `emu`、`adb`、`errs`、`buildinfo`、`logx` | 开关机、状态机、调优、执行桥、磁盘管理、错误码与退出码、隐藏子命令路由、版本与协议号（当前 `Protocol = 2`）。 |
| 平台抽象 | `win`、`macos`、`linux`、`host`、`posix`、`uiwindow` | 进程、端口、文件锁、脱离进程树启动、托盘、Wails/GTK 原生窗口子进程、DPAPI/Keychain 加密等平台实现。 |
| 客体补丁与脚本 | `guest`、`vkfix`、`ndkfix`、`hmfix`、`guestpatch`、`apk`、`regional` | 客体脚本（`internal/guest/scripts/*.sh` 须与 AUTO-MAS `res/avd/guest/` 同步）、Vulkan/ARM/图形库补丁、输入法与区域助手。 |
| 功能与扩展 | `appproxy`、`bosskey`、`bootscreen`、`diagnostics`、`gamesource`、`instsettings`、`kernelsu`、`keymap`、`playstore`、`theme`、`usage`、`windowrec` | 按应用代理、老板键、开机遮罩、诊断保留规则、模拟器导入、`modavd.toml` 解析、KernelSU、按键方案、Play 商店、主题、用量统计。 |
| 网络与维护 | `download`、`components`、`update`、`report` | 分片/断点续传下载器、Google 组件与商店/KernelSU 管理、ModAVD 整包更新与交接、配置摘要与问题包收集。 |
| 接口与工具 | `cli`、`mcp`、`ui`、`i18n`、`tools`、`testutil` | CLI 调度、MCP 双协议服务、HTTP API 与嵌入式前端（`internal/ui/web/`）、国际化翻译表、打包工具（`mkzip`）。 |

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
- **管理器发版**：开发基线不是正式发布版本。发版时只在临时副本写入 tag 版本并重建 Windows 资源，见[管理器组件发版](../component-release.md)。

### Linux x64（`build.sh`）

CLI、GTK 桌面版与纯浏览器版可独立构建（默认输出 `out/linux-x64/`，可用 `OUT_DIR` 覆盖）：

```sh
./build.sh          # 同时构建 cli 与 gui
./build.sh cli      # out/linux-x64/modavd（CGO_ENABLED=0）
./build.sh gui      # out/linux-x64/modavd-gui（CGO_ENABLED=1 -tags gtk3）
./build.sh browser  # out/linux-x64/modavd-gui-browser（CGO_ENABLED=0）
```

依赖详情见 [Linux x64 指南](linux.md#环境依赖)。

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

修改 `internal/ui/web/` 或手机页面 `internal/ui/phone/web/` 的脚本后，请在本地运行对应的 Node 测试：

```sh
node --test scripts/test_*.mjs
# 使用 ES 模块加载器的测试需加 --experimental-vm-modules
```

### 可选测试环境变量

所有测试须使用临时根目录，切勿读取或修改生产根目录及真实用户数据。

| 变量 | 用途 |
| --- | --- |
| `MODAVD_TEST_TMP` | 指定测试临时目录（按包分子目录）。 |
| `MODAVD_TEST_PYTHON` | 用于 AUTO-MAS 逐字节对照测试的 Python 3（默认取 `PATH`）。 |
| `MODAVD_TEST_IME_APK_DIR` | 包含 `modavd-ime.apk`、`modavd-ime-testapp.apk` 的目录。 |
| `MODAVD_TEST_LIVE` | 设 `1` 才运行接触本机运行中模拟器/ADB 的测试（日常勿设）。 |
| `MODAVD_TEST_METADATA` / `MODAVD_TEST_SDK` | 指向测试用 `mas-avd.json` / 含 `adb` 的 SDK 目录。 |
| `MODAVD_TEST_VKLIBS` / `MODAVD_TEST_NDKLIBS` / `MODAVD_TEST_HMLIBS` | 分别用于 Vulkan、ARM 转译层、图形库补丁的逐字节对照测试。 |

### CI 流水线

[.github/workflows/ci.yml](../../.github/workflows/ci.yml) 在 PR、合并队列、`release/**` 推送及手动触发时运行（仅改 `*.md` 与 `changelog.d/` 时跳过 Go/Node 步骤，但保留仓库检查）：

- **`windows-2025`**：`scripts/privacy.py` 隐私扫描、`scripts/test_measure_trim.py`、Node 前端测试、`gofmt`、`go test ./internal/i18n ./cmd/modavd-gui`、`go vet`、`scripts/ci-gotest.ps1`（仅 `scripts/ci-retry-allowlist.txt` 内失败可重跑放行）、`build.ps1`。
- **`ubuntu-24.04`**：`go vet`（含 `GOOS=darwin GOARCH=arm64` 交叉检查）、`go test`（`MODAVD_REQUIRE_INSTALLERX_SH=1`）。
- **`macos-15`**：原生 `go vet` 和 `go test`。PR 在 [release.yml](../../.github/workflows/release.yml) 中与预演共用 runner；分支推送和手动触发由 `ci.yml` 执行，合并队列跳过。
- **其他独立任务**：`shared-scripts`（校验 `changelog.d` 片段及 `scripts/privacy.py` 与主仓库逐字节一致）、`create-cancel`、`zizmor`（Workflow 安全审计）。

### 客体验收与助手重建

- **区域设置客体验收**：`python scripts/test_regional_guest.py --root <独立测试根> --legacy-cli <旧版 CLI> --lock <锁文件>`（须配置独立 `portBase: 34100`、`adbServerPort: 34198`、`scriptAdbServerPort: 34199`、`shareDefaultAdbServer: false`）。
- **应用保活客体验收**：将 `scripts/test_app_keepalive_guest.sh` 推至 Android 14 测试实例，运行 `sh test_app_keepalive_guest.sh /data/local/tmp/modavd-app-keepalive.sh`（约 70 秒）。
- **区域助手 DEX**：源码附带编译好的 DEX，普通构建无需 Java/Android SDK；修改 `internal/guest/regional/Regional.java` 后运行 `python internal/guest/regional/generate.py --r8 <r8-8.3.37.jar> --check`。
- **CLDR 时区表**：使用 `python internal/regional/generate.py <windowsZones.xml>` 从固定版本重建。

## 国际化

代码内用户可见文本一律使用中文原文作为翻译键。增改中文字符串后：

```sh
go test ./internal/i18n -run TestCatalog -update
```

然后补充 `internal/i18n/locales/en/` 中新增的空翻译（`TestCatalog` 会检查漏译、过期键、占位符匹配及未包入 `t()` 的页面中文）。机读输出（`--json`、MCP、错误码）与日志/问题包保持中文不变。详细规范与术语表见 [internal/i18n/README.md](../../internal/i18n/README.md)。

## 贡献规范

- **Issue 与 PR**：问题和建议统一提交至 [ModAVD Issues](https://github.com/ModAVD/ModAVD/issues)（选「管理器和命令行」）；本仓库仅接收 PR。改动前请先开 issue 讨论。
- **变更日志片段**：用户可见改动须在同 PR 新增 `changelog.d/<名称>.<feat|fix|change|remove>.md`，两行格式（第一行中文，第二行英文）。
- **双语文档同步**：`README.md` / `README.en.md` 以及 `docs/zh/` 与 `docs/en/` 下的同名文件须逐节对应，同 PR 同步更新。
- **契约兼容**：`--json`、退出码与 MCP schema 为对外契约；可自由新增字段，若删改含义须同步递增 `internal/buildinfo` 的 `Protocol`。
- **共享隐私脚本**：`scripts/privacy.py` 须与 ModAVD 主仓库逐字节一致（先在主仓库修改）；仅 `scripts/privacy-allowlist.json` 归属本仓库。
- **署名与规范**：建议使用 GitHub noreply 邮箱提交；其余约定见 ModAVD 主仓库 [CONTRIBUTING.md](https://github.com/ModAVD/ModAVD/blob/main/CONTRIBUTING.md) 与文档站[开发：管理器和命令行](https://modavd.github.io/develop/manager)。
