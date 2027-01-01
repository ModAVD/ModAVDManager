# ModAVDManager 维护规矩

**简体中文** | [English](AGENTS.en.md)

<!-- AGENTS.md 和 AGENTS.en.md 逐节对应：改了其中一份，请在同一个 PR 里把另一份也改了。AI 工具自己只会读 AGENTS.md。 -->

通用参与、分支、提交、隐私和发版规矩见 ModAVD 主仓库的 [AGENTS.md](https://github.com/ModAVD/ModAVD/blob/main/AGENTS.md)。本文件只补充管理器仓库自己的约定。

## 目录

- 根目录的 `main.go` 是命令行和 MCP 服务 `modavd.exe` 的入口，`cmd/modavd-gui/` 是图形管理器 `ModAVD.exe` 的入口，`cmd/modavd-proxyd/` 是装进实例里的按应用代理（客体一侧，Linux），`cmd/modavd-preinit/` 是安卓 17 开机时最先跑的小程序（客体一侧，Linux）。`internal/` 是它们的实现，一个文件夹一个包：主要的包各管什么见[开发指南的包说明表](docs/zh/development.md#主要内部包internal)，表里没有的用 `go doc ./internal/<包名>` 看。
- 新增、移动或审查 `internal/emu` 代码和测试时，按[模拟器目录维护流程](.AGENT/skills/maintain-emu-layout/SKILL.md)选择功能包，核对根包职责、索引与依赖。
- `build.ps1` 负责构建（输出 `out\tools\modavd.exe`、`out\ModAVD.exe`），`changelog.d/` 保存发版条目（见 `changelog.d/README.md`），`scripts/` 放页面脚本的 Node 测试、仓库检查和测量脚本。
- `tests/guards/` 放下载和分辨率的变异测试及配套离线测试，运行方法见[开发指南](docs/zh/development.md)。
- `tests/verify/` 放 Windows 磁盘整理的验证脚本和配套离线测试，运行方法见[磁盘整理契约](docs/protocols/COMPACT.md)。
- 使用和开发说明放 `docs/zh/` 和 `docs/en/`，只讲一个包的写在那个包的 README。设计文档和[管理器图标的使用限制](docs/architecture/ui-assets.md)放 `docs/architecture/`。`docs/` 根下已有的几份（翻译指南、界面文案、组件发版）留在原处。
- 协议、文件格式这类几处代码都要守的契约放 `docs/protocols/`。[macOS 更新包约定](docs/macos/MACOS.md)放 `docs/macos/`，HTTP 接口写在 `internal/ui/API.md` 和 `API.en.md`。
- Wails v3 单独升级，不并入每月的 Go 模块依赖更新；升级后按[升级 Wails 后核对](docs/zh/development.md#升级-wails-后核对)重新验证。

## 测试

仓库共用的技能放在 `.AGENT/skills/<名称>/SKILL.md`。准备提交管理器改动时，按需打开[管理器提交前检查](.AGENT/skills/check-manager-change/SKILL.md)，根据改动选择测试并整理验证结果。

- 改 Go 代码至少运行 `go vet ./...` 和 `go test ./...`，`gofmt -l .` 不能有输出。再分别设 `GOOS=darwin GOARCH=arm64`、`GOOS=linux GOARCH=amd64` 跑 `go vet ./...`；设了 `GOOS` 只跑 `go vet`，不跑 `go test`。
- 改了 Go 代码再跑一次依赖检查：`go test -count=1 -tags=archcheck ./scripts/archcheck -args "-targets=linux,windows,darwin-nocgo"`。CI 会跑，普通的 `go test ./...` 不包含它。没过时按[引擎依赖检查](scripts/archcheck/README.md)处理。
- CI（`.github/workflows/ci.yml`）在 Windows 上还会跑 `scripts/` 里的一部分 Node 测试、`build.ps1`、隐私扫描和 Python 脚本测试，在 macOS、Ubuntu 上跑 `go vet`、`go test`。改了 `internal/ui/web/` 或手机页 `internal/ui/phone/web/` 的脚本，就在本地跑对应的 `node --experimental-vm-modules --test scripts/test_*.mjs`。
- PR 的检查因为网络或机器偶发失败时，组织成员在 PR 下评论 `/rerun`（只写这一句），会重跑当前提交上失败和被取消的任务，不需要 Write 权限。先看日志，确认不是改动引起的再重跑。
- Windows GUI、更新、签名和问题包路径的改动要在 PR 里写清实际运行过的检查。
- 按[PR 模板](.github/pull_request_template.md)区分模拟测试和真实实例的结果。涉及引擎、窗口或旧实例时，说明能否搭配旧版、配套 PR 的发布顺序以及升级中断后如何恢复。

## 做事

- 脚本和测试使用临时根目录，不读取生产根目录或真实用户数据。
- 管理器的用户可见改动在同一个 PR 中补 `changelog.d/<名字>.<feat|fix|change|remove>.md`，两行：先中文、再英文。
- 界面和命令行显示的中文就是翻译的键：新加或改了中文字符串，按[翻译指南](docs/i18n.md)补英文译文（`TestCatalog` 会查）。
- 给人用的开关一律进实例的 `modavd.toml`，不新增要用户设的环境变量，文档、报错和 issue 回复里也不叫人去设。引擎或窗口只认环境变量的，由管理器读 `modavd.toml` 再传进去（`internal/instsettings/next_env.go`）。开关名用看得懂的词，注释写清什么时候改、改了会怎样；默认 `auto`。测试和构建自己用的、系统通用的（如 `HTTPS_PROXY`）不受这条限制。
- 页面的文字集中在 `internal/ui/web/js/copy.js`，写法照 `docs/ui-text.md`（能用规则查的由 `scripts/test_copy.mjs` 查）；颜色只写在 `internal/ui/web/tokens.css`。还没改版的弹窗文字仍在各自的脚本里，改到哪个就把哪个搬过去。
- 手机页的文字和颜色单独放：中英文字都写在 `internal/ui/phone/web/js/copy.js`，不进翻译表，中文写法同样照 `docs/ui-text.md`。颜色先改 `internal/ui/web/tokens.css`，再同步到 `internal/ui/phone/web/css/tokens.css`。由 `scripts/test_phone_copy.mjs` 和 `scripts/test_phone_page.mjs` 查。
- 每次改完代码、配置或构建流程，交付前都要按[文档同步流程](.AGENT/skills/sync-manager-docs/SKILL.md)检查并更新受影响的说明，无需等用户提醒。无需修改时说明原因。
- 中英成对的文档（`X.md`、`X.en.md`，或 `docs/zh/` 和 `docs/en/` 下的同名页面）两份一起改。
- `scripts/privacy.py` 和 ModAVD 主仓库的逐字节相同（CI 会核对），要改先在 ModAVD 改；只有 `scripts/privacy-allowlist.json` 是本仓库自己的。

## 管理器发版

- 管理器版本 M 和 ModAVD 整包版本 B 分开。主页与更新门槛用本机根目录的 B；CLI、MCP、GUI 和下载请求标识用当前程序的 M。整包可以连续复用同一管理器，不能为 B 改 M、资源或签名。
- 从已合入组织 `main` 的提交打规范的 `vX.Y.Z` 管理器 tag；正式构建在临时源码副本里写入 M，Windows 同步再生成两份版本资源。开发基线无需逐版修改。不得为测试推 tag 或创建 Release。
- Windows x64 双构建比对是必需验收；macOS ARM64 与 Linux x64 各自验收，缺项照实标明。核对发布附件及 `SHA256SUMS.txt`；生产发版和同 tag 重试见[操作说明](docs/component-release.md)。
