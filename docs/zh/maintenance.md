# 下载、更新和组件

**简体中文** | [English](../en/maintenance.md) · [返回首页](../../README.md) · [文档目录](README.md)

## 单独下载与哈希

- 在[管理器 Releases](https://github.com/ModAVD/ModAVDManager/releases) 查实际附件。Windows x64 为必发平台；macOS ARM64 和实验性的 Linux x64 各自单独构建，只有验收通过的平台才提供 ZIP。管理器 ZIP 不包含模拟器整包。
- 例如 Windows 选 `ModAVDManager-<M>-win-x64.zip`。用 `Get-FileHash <ZIP路径> -Algorithm SHA256` 对照同一 Release 的 `SHA256SUMS.txt`。解压后的 `modavd-manager.json` 标明管理器版本 M 和各文件摘要；Windows 程序为 `ModAVD.exe` 和 `tools\modavd.exe`。
- 单独下载时请解压到自己的文件夹，用 `--root` 或 `MODAVD_ROOT` 选择已有根目录，不覆盖整包中的文件。macOS 组件仅做 ad-hoc 完整性签名，不带 Developer ID 签名或公证。
- 独立包用来试用，不会改动已有根目录，也不会自动更新，换版本时手动下载替换。整包[更新](#更新-modavd)时会带上配套的管理器。

## 更新 ModAVD

`modavd update` 用于更新根目录里的完整 ModAVD 包（模拟器、组件、脚本以及 `ModAVD.exe`、`tools\modavd.exe`）。它与 AUTO-MAS 的一键更新共用 `<根>\.update\` 目录和状态文件，任意一侧中断均可由另一侧继续完成或回退。

> [!IMPORTANT]
> 更新只会执行你明确指定的步骤，不会自动联网或在后台下载。且仅替换包内文件：`avd\`、`sdk\platform-tools`、`sdk\system-images`、`logs\` 不会被修改，`mas-avd.json` 仅更新 `components.emulator` 并追加 `updateHistory`（若 `mas-avd.json` 设置了 `sdkRoot` 则拒绝更新）。

### 常规步骤

```powershell
modavd update status    # 仅查看本地状态（默认）
modavd update check     # 检查远端最新版本
modavd update prepare   # 下载、按 modavd-manifest.json 核对并暂存（实例可保持运行）
modavd update install   # 必要时先 prepare，然后替换文件（须先关掉全部实例与管理器）
modavd update recover   # 补完或回退上次中断的更新（其他步骤开始前也会自动执行）
```

- `install` 会自动关闭本根目录正在运行的 `modavd mcp` 服务（AI 助手下次调用时将启用新版）。若有其他程序占用文件，则不作任何修改（退出码 `5`），并保留暂存包供下次重试。
- 整包更新下载期间，可以在「设置 → 更新」、状态栏或「问题反馈 → 操作记录」中取消。GitHub 分段下载会显示当前分段已收到的数据量和此前已完成分段的合计。收到数据但进度不足 1% 时，页面显示「<1%」。点击取消后，任务先显示「正在取消」，等到显示「已取消」就能重新更新或导出日志。安装交接后不能取消。
- 管理器「设置 → 更新」会在准备完成后阻止新的实例操作，待任务空闲且安全关机后，将安装任务交接给 `tools\modavd.exe update install --after-pid … --reopen …` 并退出；更新无论成功与否都会重新打开管理器（日志位于 `logs\modavd-update.log`，结果保存在 `.update\manager-results\<ID>.json` 仅提示一次）。

在 Windows 上，如果能识别已安装的整包版本，但 Next 引擎文件不完整，`modavd update check` 和管理器的「检查更新」会说明能否用同版本或新版整包补齐。更新源只有旧版时不会降级。如果本机已暂存可用的整包，管理器仍会显示可安装的暂存版本。

在 Windows 上，如果新版整包带有 `qemu-img.exe.manifest`，管理器增量更新时也会让磁盘工具重新读取这份清单。

### Linux 整包

Linux x64 整包（`ModAVD-<版本>-linux-x64.tar.gz`）只能在管理器里更新：运行根目录里的 `modavd-gui`，在「设置」→「更新」里检查并安装。命令行的 `update status` 和 `update check` 可用，`prepare`、`install`、`recover` 会提示去管理器操作。

- 更新前会核对已安装的文件。改过整包里的文件，或在整包的文件夹里放了自己的文件，就不会自动更新，提示里会列出这些文件。多出来的文件移走后就能更新，改过的文件请备份后[手动更新](#手动更新-linux-整包)。
- 有 `modavd mcp`、别的 `modavd` 命令或单独开着的 Fishtank 窗口时，不关任何实例，提示里会写明程序名和 pid，关掉后再点「更新」。FlutterUI 可以一直开着，换好后会自动连上新的管理器；界面本身要重新打开才是新版。
- 只替换新旧整包清单里的文件。`sdk`、`avd`、`downloads`、`logs`、`mas-avd.json` 和自己放的其他文件都不动，设了 `sdkRoot` 也能更新。
- 更新中断电、进程被结束，或者新的管理器没能启动，都会恢复原来的版本；恢复后设置里会写明原因。新的管理器启动时的输出在 `logs/modavd-update.log`。
- 安装目录所在的磁盘要支持原子交换（ext4、Btrfs、XFS 都可以）。不支持时请[手动更新](#手动更新-linux-整包)。
- 根目录不是整包时（比如单独下载的管理器配上自己的 SDK），设置里会写明需要手动更新，也不会联网检查。

#### 手动更新 Linux 整包

不要直接把新整包解压到旧整包上：旧版有、新版没有的文件会留下来，以后就不能自动更新了。也不要把 `sdk` 和 `avd` 移到新的文件夹：实例的磁盘记着它们的完整路径，移动后可能开不了机。

1. 从 [ModAVD 的发布页](https://github.com/ModAVD/ModAVD/releases)下载 Linux x64 整包，先解压到别处。
2. 关掉所有实例和管理器。
3. 把根目录里整包自己的文件移到别处：`modavd`、`modavd-gui`、`modavd-manifest.json`、`install-desktop.sh`、`LICENSE`、`LICENSES`、`NOTICE`、`README.md`、`README.en.md`、`ui/fishtank`、`ui/flutter`，有隐藏文件夹 `.modavd-updating` 时也移走。没有的跳过。`sdk`、`avd` 和 `mas-avd.json` 不要动。
4. 把解压出来的文件放进根目录，空的 `sdk` 文件夹不用放。
5. 打开管理器，确认实例能正常开机后，再删掉移走的旧文件。

### 更新源与凭据

- **查新版本**：不论选哪个更新源，都同时问 Mirror 酱（不带 CDK）和 GitHub，以 Mirror 酱为准；它查询失败或没有本平台的整包时，用 GitHub 的结果。GitHub 上的版本更高时，另外在 `github_newer` 和 `notices` 里说明。`--source github` 只查 GitHub。下载仍按所选的更新源。
- **更新通道**：默认只收正式版。在「设置」→「更新」→「更新通道」选「预览版」后，还会收到 `X.Y.Z-beta.K`，取正式版和预览版中较新的一个。预览版会早于正式版发布，可能尚未完成全部测试。通道按根目录保存在 `mas-avd.json`，不影响其他根目录。
  - 同号的正式版比它的预览版新，正式版发布后可以直接更新过去。换回正式版不会降级：当前预览版会保留，直到有更新的正式版；已经下载好的预览版不再安装。
  - 预览版目前只有 Windows 整包。不支持预览版的旧管理器收不到预览版，要先更新到支持的正式版。
- **GitHub**：公开更新无需生成或填写 GitHub token。管理器从 `ModAVD/ModAVD` 最近 30 个正式版本（Linux 是 100 个）中选择含本平台整包的最高版本。匿名查询返回 HTTP 403 或 429 时，管理器会尝试读取 GitHub 标为 Latest 的版本及其官方清单和公告。只有本平台整包的大小、摘要和升级条件齐全才继续。
  - 官方链接优先通过 HTTP Range 按文件增量下载。若服务器不支持 Range、变动超过 40% 或 3000 个文件、或校验失败，则自动回退整包下载。启用镜像且有可用的官方摘要时，切换下载方式不另行提示。
- **Mirror 酱（MirrorChyan）**：需要 CDK。Windows 在本机清单可用时请求增量包，macOS 只请求整包。获取下载地址失败时会回退到 GitHub，并在 `notices` 中说明。Linux 整包只从 GitHub 更新，每次下载整包。
- **凭据加密**：
  - **Windows**：CDK 与 GitHub Token 使用 Windows DPAPI 加密存于 `%LOCALAPPDATA%\ModAVD\update-settings.json`。
  - **macOS**：使用 AES-GCM 加密存于 `~/Library/Application Support/ModAVD/update-settings.json`，包装密钥存于当前用户的 Keychain。钥匙串锁定或未授权时，无法保存新凭据，原文件保持不变。
  - **Linux**：没有受保护的存储，不能保存 CDK 和 GitHub token，设置里没有这两项和更新源。更新代理、GitHub 下载镜像保存在 `${XDG_CONFIG_HOME:-$HOME/.config}/ModAVD/update-settings.json`。
  - 只切换更新源时，即使暂时无法解密，已保存的 CDK 和 GitHub token 也会保留。若设置文件无法读取、格式有误或含有当前版本不认识的字段，管理器会保留原文件并提示保存失败。
- **调用方单次覆盖**：`status`、`check`、`prepare`、`install` 支持 `--source github|mirrorchyan`、`--channel stable|beta` 和 `--cdk-dpapi <base64>`（仅覆盖本次，不保存、不写入日志或返回；传空串 `""` 表示本次禁用 CDK）；`--automas-version <V>` 可校验新版最低要求的 AUTO-MAS 版本；由别的程序这样调用、又没有给 `--channel` 时，使用正式通道。

### 更新代理

在管理器的「设置」→「更新」→「更新代理」填写代理地址并保存。端口必填，不能带用户名或密码。`127.0.0.1:7890` 默认使用 HTTP，也可以写 `http://`、`https://` 或 `socks5://` 前缀。清除地址后恢复自动选择。保存或清除后，管理器会重新检查更新。

管理器和 `modavd update` 共用当前用户的设置。默认先看 `HTTPS_PROXY` 和 `HTTP_PROXY`，未设置时使用系统静态代理（如有）。自动选择时会遵守 `NO_PROXY`，不执行 PAC 脚本。

指定代理后，GitHub 和 Mirror 酱的更新检查、下载（包括重定向、分段请求和重试）都使用该代理。访问回环地址时直连。代理连不上时不会自动改为直连。此设置不影响组件下载、实例内的应用代理或其他程序。

### GitHub 下载镜像

在「设置」→「更新」→「GitHub 下载镜像」选择下载顺序。管理器和 `modavd update` 共用此设置，可同时使用更新代理。

| 模式 | GitHub 更新包下载顺序 |
| --- | --- |
| 自动（默认） | 先用 GitHub 官方链接，保留 HTTP Range 增量更新。失败后依次尝试 `gh-proxy.org`、`ghproxy.net`、`gh-proxy.com` |
| 关闭 | 只用 GitHub 官方链接 |
| 自定义 | 先用自定义镜像，再试 GitHub 官方链接和内置镜像，跳过重复地址 |

镜像只下载整包，支持断点续传，并用官方摘要校验。缺少官方链接或摘要时只走官方渠道。下载失败时自动换到下一条线路，全部失败才提示。取消下载或发生磁盘错误时立即停止。

镜像站能看到公开下载链接和出口 IP，收不到 GitHub token 或 CDK。版本查询、Mirror 酱请求和组件下载都不走镜像。从 Mirror 酱回退到 GitHub 下载时按上表处理。保存设置和检查版本均不会验证镜像能否使用。

自定义 HTTPS 前缀可以带子路径，末尾的 `/` 可省略，不能含凭据、查询参数或片段。填入 `https://mirror.example/proxy/` 后，管理器会把 GitHub 整包链接接在后面，得到如下地址。

```text
https://mirror.example/proxy/https://github.com/ModAVD/ModAVD/releases/download/v0.60.1/ModAVD-0.60.1-win-x64.zip
```

### 进度输出（`--json`）

stderr 中每条进度日志包含额外字段 `progress`：

```json
{"time":"…","level":"info","msg":"…","progress":{"stage":"downloading","percent":12.3,"done_bytes":123,"total_bytes":1000}}
```

`stage` 可为 `checking`（仅 `check`）、`downloading`、`extracting`、`verifying`、`installing`。`downloading` 首行即带真实进度（约每 2 秒一条，结束必出一行）；其余阶段开始时输出一行 `percent: -1`。`--quiet` 会隐藏 info 级进度。

### macOS

macOS 没有整包可更新，见 [macOS 指南](macos.md#更新)。

## 补全 Google 组件

Google 的 `adb`（`platform-tools 37.0.1`）和系统镜像受《Android SDK 许可协议》约束，不随 ModAVD 分发，需通过 `modavd components fetch` 或管理器「组件 → 下载组件」下载。

| 平台 | `components fetch` 支持情况 | 补全内容 |
| --- | --- | --- |
| Windows x64 | 支持 | `adb` 和 Android 17 Google Play 系统镜像（约 `2.2 GB`）。Android 14 镜像与经典商店文件不再提供下载，既有文件照常可用。 |
| Apple Silicon macOS（cgo 构建） | 支持 | `adb` 和 Android 17 Google Play `arm64-v8a` 镜像（约 `2.2 GB`）。不下载引擎。 |
| Linux x64 | 不支持 | 请按 [Linux x64 指南](linux.md#准备根目录和-sdk) 手动准备 SDK。 |

### 许可协议与下载源

- 首次运行会从镜像获取 `repository2-3.xml`（及 macOS 的 `sys-img2-3.xml`）中的许可协议全文，输入 `y` 后才会下载。
- 自动化使用 `--accept-license` 跳过交互询问（仍会拉取并打印协议全文）；`--json` 模式下**必须**显式传入 `--accept-license`，否则一律报 `usage`（退出码 `2`）。
- 默认镜像顺序：`googledownloads.cn` → 腾讯云镜像 → `dl.google.com`。可通过 `components source [auto|googledownloads_cn|tencent|google]` 记住选择，或用 `--mirror ID` / `--mirror-url URL` 单次覆盖。

### 断点续传、校验与安全限制

- 与 `update` 共用下载引擎：写入 `.part` 文件并用 HTTP Range 续传，携带 `Accept-Encoding: identity`（拒绝压缩响应），最多 10 次重定向，User-Agent 为 `ModAVDManager/<版本>`。
- 遇到 HTTP 4xx、大小不符、压缩内容或超时立即切换下一镜像；其余错误在同一镜像最多重试 3 次（间隔 3 秒）。
- 默认超时：连接 `--connect-timeout 20` 秒、停顿 `--stall-timeout 30` 秒、清单 `--manifest-timeout 40` 秒（`update` 暂无对应参数）。
- 代理优先级：`HTTPS_PROXY` / `HTTP_PROXY` 环境变量 → Windows「Internet 选项」手动代理（`NO_PROXY` 对两者生效；不支持 PAC）。
- 先解压至 `sdk\.staging\` 并完成文件、版本与哈希校验后再原子移入目标目录；旧的不完整目录会改名为 `<目录>.incomplete-<时间>` 保留（避免丢失）。默认装好后删除压缩包（`--keep-downloads` 保留）。
- 前置拒绝条件：路径含非 ASCII 字符、非 ModAVD 根目录、`mas-avd.json` 设有 `sdkRoot`、磁盘空间不足（下载 + 解压 + `500 MB` 余量）。
- 仅写入 `downloads\`、`logs\fetch-components.log`（及同目录 `.lock`）、`sdk\.staging\` 与对应组件目录；不碰 adb server、不写注册表、无需管理员权限。

### `status`、`check` 与 `prune-legacy`

- `components status` 与 `check` 遵循较宽松的关键文件存在检查（与 AUTO-MAS 一致）；`components fetch` 检查更严格（非空且核对钉住的哈希与版本），因此可能出现 `status` 显示已装但 `fetch` 仍重装并备份旧目录的情况。
- Windows 上 `check` 的 `ready` 仅判断**已有实例**能否开机：只有经典实例且 Android 14 组件齐全时仍为 `ready`（缺 Android 17 镜像仅作「新建实例」提示）；空根目录或存在新引擎实例时 Android 17 镜像为必需项。
- `modavd components prune-legacy [--yes]` 用于查看或清理 `0.51` 预览版遗留的 Android 17 调试版镜像和商店组件。

## Google Play 商店

- **Windows 新引擎（Android 17）**：新建实例自带 Play 商店，`modavd playstore <i> status` 在关机时也返回 `built-in`，不支持 `install` / `uninstall`。
- **Apple Silicon macOS**：用 `modavd components fetch --engine next` 准备自带商店的 Android 17 镜像，无需另行下载或导入商店文件。

### Windows 经典引擎（Android 14）

经典引擎镜像自带 Play 服务但无商店，需通过五个文件（商店、Google 签名 Play 服务、GSF、合作伙伴设置、商店 fs-verity 证书）写入执行桥的可写系统覆盖层：

1. **准备五个文件**（保存在 `sdk\playstore\`，不计入必需组件）：
   - **导入自有文件**：Windows 上已不再提供 Android 14 商店下载。使用 `modavd components import-playstore <文件或文件夹>…`（或在管理器「组件 → 可选组件」中点击「选择文件…」，存在安卓 14 实例时显示），传入官方 `x86_64-34_r14.zip`（1,510,752,654 字节）或五个独立文件本身。文件仅读取、不下载、不问许可，任何不匹配或缺失都会拒收（退出码 `9`）。
2. **安装 / 卸载**：
   - `modavd playstore <i> install`：要求实例具备执行桥且根目录已有五个文件。安装会替换测试签名组件、隐藏镜像占位应用 `LicenseChecker` 并冷启动一次。
   - `modavd playstore <i> uninstall`：停用商店、移除更新与文件、冷启动后恢复占位应用。安装商店后须先卸载商店才能卸载执行桥。
   - 若安装中途失败且无法完全回滚，状态会标记为 `partial`，可再执行 `install` 补全或 `uninstall` 移除。
3. **未认证设备处理**：
   - 实例未通过 Play 保护认证时，在线执行 `modavd playstore <i> gsfid`获取十进制 / 十六进制 ID，然后前往 <https://www.google.com/android/uncertified/> 登记。也可以在管理器的实例设置中打开「Play 商店」，按页面下方的步骤复制编号并打开登记页面。若提示 `no_gsf_id`，请保持联网等待 1–2 分钟重试。
   - 依赖 Play Integrity 的游戏多半无法通过校验（镜像为 userdebug 测试密钥）。

## KernelSU（实验）

> [!CAUTION]
> 第三方 KernelSU 模块在客体内以 **root 权限**运行，请仅使用可信来源。启用后客体原有 root 痕迹仍在，并会新增 KernelSU 管理应用与内核模块等特征，部分游戏可能拒绝运行或处罚账号。

- **Windows 经典引擎（Android 14，API 34）**：
  1. 准备组件（5 个文件：`kernelsu.ko`、`ksuinit`、`ksud`、KernelSU Manager APK、`meta-overlayfs.zip`）：在管理器「组件 → 可选组件」下载（存在安卓 14 实例时显示），或单独运行 `modavd components fetch --kernelsu`（官方 LKM 来自 [ModAVDKernelSU](https://github.com/ModAVD/ModAVDKernelSU/releases) 并核对大小与 SHA-256；**不可**与 `--engine`、`--accept-license`、`--mirror` 等其他 `fetch` 选项组合，否则返回 `usage`、退出码 `2`）。自编模块可通过 `modavd components import-ksu <文件或文件夹>… --lkm-sha256 <SHA256>` 导入，须匹配完整内核版本。
  2. 为单台实例启用与管理模块：

     ```powershell
     modavd ksu 0 install
     modavd ksu 0 status
     modavd ksu 0 modules
     modavd ksu 0 module install <模块.zip>… [--no-reboot]
     modavd ksu 0 module remove <id> [--no-reboot]
     ```
  3. 异常恢复与卸载：运行 `modavd ksu 0 uninstall` 恢复原版启动（默认保留客体应用和数据）；加 `--purge --yes` 可同时清理受管理的 KernelSU 专用数据与管理应用（保留共享模块目录）。

  以上操作也可以在管理器的实例设置中打开「KernelSU」完成：启用、查看和安装或卸载模块、停用。停用后仍可在此页面删除保留的 KernelSU 应用和授权记录。
- **Windows 新引擎（Android 17）**：KernelSU 随整包提供，默认用于向 `adb shell` 提供 root。应用 Root 与关闭选项见[实例设置：应用 Root](instances.md#应用-root新引擎) 及 `modavd.toml` 的 `next_kernelsu`。
- **Linux Next**：可选功能的组件目录与启用条件见 [Linux 指南](linux.md#机型和-arm64-转译)。

经典和新引擎的上游 KernelSU 文件分别使用组织的 3.3.1、3.3.2 原样镜像，文件名、大小和校验值不变；经典所需的 meta-overlayfs 仍从自己的上游项目下载。

**已知问题**：启用 KernelSU 后，每次系统调用约慢 `12–25%`（对游戏帧率的影响尚未量化，详见 [ModAVD/ModAVD#311](https://github.com/ModAVD/ModAVD/issues/311)）。进行性能测试或跑分时请使用未启用 KernelSU 的实例。

## adb 授权

安卓只接受名单里的电脑用 adb 连接，名单是客体里的 `/data/misc/adb/adb_keys`。Windows 新引擎的 Google Play 实例每次开机都会把这台电脑的公钥加进去，换过电脑或重新生成过 adb 密钥，重新开机就能连上，MAA 等使用同一把密钥的工具也一样。

- **用哪一把**：运行管理器的 Windows 用户的 `%USERPROFILE%\.android\adbkey.pub`，只取公钥本身，不带后面的用户名和电脑名。私钥 `adbkey` 不读取。还没有这个文件时，管理器先启动私有 adb 服务，由 adb 生成它；仍然没有就不处理。
- **怎么加**：公钥随开机用的内存盘（`<根>\guest-patches\ksu-*.img`）进入客体，在安卓框架启动前写入。名单里已有就不写，其他电脑的公钥不删除、不改动。开机后再关掉安卓「7 天没连接就取消授权」的设置。
- **授权已经过期**：安卓启动时会去掉过期的公钥，客体程序要等开机完成才能补上。这一次开机仍可能弹授权框，管理器会自动点「允许」；从下一次开机起就不再过期。
- **条件**：数据盘不加密，`next_kernelsu` 和 `next_control` 都开着。不满足时和以前一样，只有第一次开机时交给客体的公钥有效，别的要在授权框里允许。
- **不想自动授权**：在实例的 `modavd.toml` 的 `[guest]` 下写 `next_control = "off"`，下次冷启动生效。已经加进名单的公钥要到开发者选项里选「撤消 USB 调试授权」清掉。不关 `next_control` 时，撤消后下次开机会再加上。
