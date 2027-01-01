# 命令行参考

**简体中文** | [English](../en/cli.md) · [返回首页](../../README.md) · [文档目录](README.md)

```text
modavd [--root <目录>] [--json] [--quiet] [--verbose] <命令> [参数]
```

文中 `modavd` 在 Windows 整包中指 `.\tools\modavd.exe`，在 Linux 构建目录中指 `./modavd`。Windows 上的 `ModAVD.exe` 也能运行这些命令，[少数除外](manager.md#命令行选项)。`modavd help` 只列当前构建与平台能用的命令，`modavd help <命令>` 查看它支持的参数。没有列出的命令仍可运行，会返回不支持的原因。

快速跳转：[查询与帮助](#查询与帮助) · [实例生命周期](#实例生命周期) · [开关机和启动应用](#开关机和启动应用) · [应用与客体工具](#应用与客体工具) · [磁盘管理](#磁盘管理) · [检查与诊断](#检查与诊断) · [组件与更新](#组件与更新) · [机读输出与状态契约](#机读输出与状态契约) · [退出码与错误码](#退出码与错误码)

## 全局约定

| 全局选项 | 说明 |
| --- | --- |
| `--root <目录>` | ModAVD 根目录。未指定时依次取环境变量 `MODAVD_ROOT`、可执行文件所在目录或其上一级。 |
| `--json` | stdout 仅输出一行 JSON 契约信封；日志与进度以 NDJSON 写入 stderr。 |
| `--quiet` | 仅输出警告与错误日志（`Warn` 及以上）。 |
| `--verbose` | 输出调试日志（`Debug`）及错误原因。 |

- 全局选项可写在命令前或命令后，但 `adb`、`shell` 的透传参数须写在命令自身选项之后。
- 实例编号 `<i>` 支持 `3` 或 `mas_3`（范围 `0–9`，保留编号 `5` 除外）。
- 内存格式支持 `6144`、`6144M` 或 `6G`。
- 通过 `MODAVD_LANG=en` 或 `zh-CN` 可覆盖单次进程的人读输出语言（`--json`、`adb`、`mcp` 及 `shell` 客体输出不受影响）。

## 查询与帮助

| 命令 | 语法 | 用途与说明 |
| --- | --- | --- |
| `list` | `modavd list` | 列出全部实例及其状态、ADB 地址、端口与配置。 |
| `info` | `modavd info <i>` | 查看单台实例的详细信息（端口、共享内存、配置、路径等）。 |
| `status` | `modavd status <i>` | 查看单台实例当前运行状态、启动步骤与新建进度。 |
| `layer-fps` | `modavd layer-fps <i> [--json]` | 只读测量前台图层的呈现帧率。保持单个应用全屏显示约 3 秒。 |
| `usage` | `modavd usage` | 按实际占用统计实例（含已核验的外部实例）、组件、缓存、日志与其他文件，另列整包所在盘的剩余空间。跳过符号链接与重解析点。 |
| `servers` | `modavd servers` | 确保私有 ADB 服务与脚本专用 ADB 服务正在运行。 |
| `version` | `modavd version` | 输出正在运行的管理器版本、协议版本和 Go 版本，不是整包版本（无需根目录）。 |
| `mcp` | `modavd mcp` | 通过 stdio 启动 [MCP 服务](mcp.md)。 |
| `help` | `modavd help [命令]` | 显示全部命令或单个命令的帮助说明。 |

`modavd layer-fps 0 --json` 在运行中的实例 0 读取一个前台 SurfaceView 的实际呈现时间戳。适用于能提供这些记录的 Android 镜像。一次采样约 3 秒，全程保持同一应用全屏显示。图层切换、时间戳丢失或新增呈现少于两次时会提示重试。

`present_fps` 为新增呈现次数 `presented` 除以采样时长 `seconds`。`fps_low`、`fps_high` 给出计入起止查询耗时和时钟精度的范围。`intervals` 和 `p95_ms` 分别为新增呈现的相邻间隔数及其第 95 百分位（毫秒）。`display_hz`、`render_hz`、`sf_period_hz` 分别来自虚拟屏、系统渲染调度和 SurfaceFlinger 的周期。呈现帧率不能说明游戏逻辑每秒更新多少次。采样不会修改帧率设置。

## 实例生命周期

### 引擎资源限制

| 参数 | 经典引擎（`classic`） | 新引擎（`next`，Android 17） |
| --- | --- | --- |
| 内存 | `3072 / 4096 / 5120 / 6144 / 8192 MB`（默认 `6144`） | `1024–8192 MB` 任意整数（默认 `6144`） |
| CPU 核数 | `2 / 4 / 6`（默认 `6`） | `1–6` 任意整数（默认 `6`） |
| 帧率 / 刷新率 | `15 / 30 / 60 Hz`（默认 `60`；其他值向下取档，高于 60 取 60） | `15 / 30 / 60 / 75 / 90 / 100 / 120 / 144 / 165 / 180 / 200 / 240 / 280 / 300 / 360 / 480 / 500 Hz`（默认 `60`；旧 `1–1000 Hz` 保持不变） |

### `create`

**用途**：创建一台或多台实例，并在后台无头开机完成初始化与正常关机（参见[新建进度](#新建进度)）。

**语法**：

```text
modavd create [--index N | --count N] [--title T] [--storage-dir DIR] [--memory 6G] [--cpu N]
              [--data-gb auto|N] [--data-encryption encrypted|none] [--fps F] [--resolution 1080|720|WxH] [--dpi auto|N]
              [--orientation landscape|portrait] [--language host|preserve|语言]
              [--timezone host|preserve|IANA]
              [--engine next] [--stock-installer] [--timeout 1200]
modavd create --resume N
```

| 参数 | 默认值与说明 |
| --- | --- |
| `--index N` | 指定实例编号；省略时优先取最大编号后的第一个空位（无空位再向前找）。 |
| `--count N` | 批量新建 `1–9` 台（与 `--index`、`--resume` 互斥）；先预留全部编号，单台失败不中断后续。 |
| `--title T` | 显示名称（批量创建时自动追加 ` 1`、` 2`…）。 |
| `--storage-dir DIR` | Windows 新引擎新建或复制时，选择本地 NTFS 或 ReFS 固定磁盘上的[实例存放位置](instances.md#实例存放位置)。自动分配编号时跳过同名文件或文件夹。留空使用整包的 `avd` 文件夹。 |
| `--memory M` / `--cpu N` / `--fps F` | 见上方[引擎资源限制](#引擎资源限制)。 |
| `--data-gb auto\|N` | `auto`（默认，256 GB 稀疏盘）或 `16–512` GB 固定大小。详见[数据盘](instances.md#数据盘)。 |
| `--data-encryption` | Windows 新引擎 Google Play 实例默认不加密 `/data`（`none`）；新建时可指定 `encrypted`。其他平台请省略。 |
| `--resolution 1080\|720\|WxH` | 默认 `1080`（1920×1080）。可选 `720`（1280×720）或[自定义宽高](instances.md)，如 `1600x900`。 |
| `--dpi auto\|N` | `auto`（默认跟随分辨率）或 `160 / 240 / 280 / 320 / 400 / 480`。 |
| `--orientation` | `landscape`（默认）或 `portrait`。 |
| `--language` / `--timezone` | 仅 Windows，首次开机设置一次，见[语言和时区](instances.md#语言和时区windows)。 |
| `--engine` | 新建仅支持 `next`（默认，Android 17 Google Play）。Windows 已有的经典实例仍可使用，macOS 和 Linux 只支持 Next。 |
| `--no-bridge` | 仅 Windows 为旧脚本保留，对新建的 Next 实例无效。 |
| `--stock-installer` | 仅 Windows：新建的实例用安卓自带的[应用安装器](instances.md#应用安装器新引擎)，不带 InstallerX。 |
| `--timeout 秒` | 初始化总超时，默认 `1200` 秒（超时先正常关机并记为 `create_failed`）。 |
| `--resume N` | 重做创建失败实例的初始化（不与其他选项同用）。 |

**示例**：

```powershell
modavd create --title "Arknights" --cpu 4 --memory 4096 --fps 60 --resolution 1080
modavd create --count 2 --title "Worker" --resolution 720
modavd create --resume 2
```

### `set`

**用途**：修改实例设置（至少指定一项）。诊断模式与老板键立即生效，其余设置下次开机生效。

**语法**：

```text
modavd device-options <i>
modavd set <i> [--title T] [--memory M] [--cpu N] [--fps F] [--resolution 1080|720|WxH]
               [--dpi auto|N] [--orientation landscape|portrait] [--data-gb auto|N]
               [--language host|preserve|语言] [--timezone host|preserve|IANA]
               [--diagnostics on|off] [--sound always|window|off]
               [--app-keepalive on|off] [--boss-key 组合|none]
               [--next-translator auto|google|digitalis] [--graphics-backend vulkan|opengl]
               [--show-window-fps on|off] [--smart-memory-optimization on|off] [--device-profile ID]
               [--next-installer auto|installerx|stock]
               [--frame-generation off|fsr|xess|dlss] [--frame-multiplier N]
               [--super-resolution off|1080p|1440p|2160p]
               [--soc-manufacturer NAME] [--soc-model NAME] [--gl-vendor NAME] [--gl-renderer NAME]
```

| 参数 | 说明 |
| --- | --- |
| `--data-gb auto\|N` | 仅支持扩容，不缩盘，保留游戏数据。新引擎需关机且开启 KernelSU。详见[数据盘](instances.md#数据盘)。 |
| `--sound` | `off`、`window`（仅带窗口开启，新实例默认）或 `always`（兼容旧值 `on`）。 |
| `--app-keepalive` | `off`（默认，后台 60 秒结束第三方应用）或 `on`。 |
| `--diagnostics` | 仅 Windows：`on` 或 `off`（立即生效，关闭会立即清理日志）。详见[诊断模式](manager.md#诊断模式)。 |
| `--boss-key` | 仅 Windows：全局快捷键（如 `Ctrl+Alt+Shift+1`）或 `none`（立即生效）。详见[老板键](manager.md#老板键和托盘)。 |
| `--next-translator` | Windows 和 Linux 新引擎的 ARM64 转译层，下次冷启动生效。默认值和要求见[高级设置](advanced.md#modavdtoml)。 |
| `--graphics-backend` | 仅 Linux 新引擎的 Google Play 实例，需要硬件渲染：`vulkan`（默认）或 `opengl`，下次冷启动生效。`opengl` 会加载 KernelSU，允许客体 `adb shell` 使用 root。见[高级设置](advanced.md#modavdtoml)。 |
| `--show-window-fps` | 仅 Windows 和 Linux 新引擎：`off`（默认）或 `on`，在窗口里显示 Android 帧率，重新打开窗口后生效。 |
| `--smart-memory-optimization` | 仅 Windows 新引擎：`off`（默认）或 `on`，立即生效。减少内存占用，但游戏可能卡顿。 |
| `--next-installer` | Windows 新引擎 Google Play 实例的应用安装器：`installerx` 安装 InstallerX-Revived（已安装时更新到整包里的版本），`stock` 卸载它并换回安卓自带的，`auto` 目前和 `stock` 一样。下次冷启动生效，见[应用安装器](instances.md#应用安装器新引擎)。 |
| `--frame-generation`、`--frame-multiplier` | 测试功能，仅 Windows 新引擎：补帧和倍率（2–6，默认 2），重新打开窗口后生效。要先下载对应的[补帧组件](#components)。详见[补帧和超分辨率](manager.md#补帧和超分辨率测试)。 |
| `--super-resolution` | 测试功能，仅 Windows 新引擎：将窗口中的画面放大到所选分辨率，重新打开窗口后生效。 |
| `--device-profile` | 新引擎机型 ID；`default` 恢复系统机型。 |
| `--soc-manufacturer`、`--soc-model`、`--gl-vendor`、`--gl-renderer` | Windows 和 [Linux](linux.md#机型和-arm64-转译) 新引擎的 SoC 厂商、型号和 OpenGL ES 厂商、渲染器名称。需要 Google Play 镜像和 KernelSU。省略保留，空串清除，冷启动生效。 |

`modavd --json device-options 2` 查看实例 2 的机型、可用状态和建议名称。例：`modavd set 2 --device-profile oneplus-15 --soc-manufacturer QTI --soc-model SM8850 --gl-vendor Qualcomm --gl-renderer "Adreno (TM) 840"`。`modavd set 2 --gl-renderer=` 只清除渲染器名称。

### `clone` 与 `delete`

| 命令 | 语法 | 说明与限制 |
| --- | --- | --- |
| `clone` | `modavd clone <i> [--title T] [--shared] [--storage-dir DIR]` | 将已关机的 Android 17 实例复制到新编号和端口。默认完整复制。原实例正在删除或缺少必要的磁盘文件时，管理器会停止复制。`--shared` 共用只读盘并保留独立修改，不能与 Windows 的 `--storage-dir` 同用。Android 14 不支持复制。 |
| `export` | `modavd export <i> <file.modavd>` | 导出已关机的实例（Windows 打包版新引擎 Android 17 Google Play x86_64）。备份含游戏、客体数据和基础实例设置，可能含登录状态；不覆盖已有文件，请勿公开分享。 |
| `import` | `modavd import <file.modavd> [--title T]` | 从可信的备份导入一台新实例。目标根目录需有相同的原版系统镜像，且镜像和实例目录在同一磁盘。导入保留数据盘的加密设置。预设分辨率的加密和未加密实例分别沿用第 1、2 版归档。自定义分辨率用第 3 版保存宽高，旧管理器会拒绝导入。管理器自动分配新编号、保持关机，不覆盖原有实例。不指定 `--title` 时，重名的实例会自动加上数字，未命名的实例使用新编号的默认名称。保留客体数据和基础硬件设置，不带宿主路径、代理、快捷键和外部绑定；带额外 SD 卡的实例暂不支持备份。空洞和未改动的后备数据不会重复写入归档；导入、以及导出含压缩磁盘的实例时，需要额外空间存放临时磁盘。管理器上方点「导入实例」，源实例的设置页「更多」里有「导出实例」。 |
| `delete` | `modavd delete <i> [<j> …] --yes` | 永久删除已关机实例及数据盘。Windows 上若删除中断，先关闭占用文件或目录的程序，核对编号、路径和剩余文件，确认都可删除后再重试。批量删除时跳过运行中或忙的实例，退出码取首个失败项。 |
| `forget-storage` | `modavd forget-storage <i> --yes` | 仅限 Windows。已登记的外部实例无法访问时，确认只移除本地登记并释放编号，保留外部数据。恢复原路径也不会自动找回实例。 |

在 Windows 下，部分存储卷会自动保留文件中的空洞，却无法列出已分配区间。此时复制稀疏盘可能需要读完整个文件。若目标卷无法保留空洞，管理器会按文件完整长度重新检查可用空间。

### 共享数据盘

关机后，在「复制实例」中选择「共享只读存储」，或运行 `modavd clone 8 --shared`。原实例和副本都使用 `avd/.modavd-shared` 里的只读数据盘，各自在独立写入层保存修改。新实例有自己的编号和端口，复制时会保留应用、登录状态和设备标识。避免同时登录同一账号。共享只适合同一用户、同一默认实例目录下的实例。

| 关机后运行 | 用途 |
| --- | --- |
| `modavd disk 8 shared` | 查看共享对象、独立写入层、只读盘与索引的占用。合计多台时，同一对象只计一次。 |
| `modavd disk 8 share` | 按内容合并已有的独立实例。先对一台执行，再对其他同容量实例执行。已共享的盘只需补建一次索引。 |
| `modavd disk 8 verify-shared` | 读取只读底盘并核对索引和 SHA-256。快速复制后如果还没有索引，第一次执行会建立校验基准，再次执行才会比对。 |
| `modavd disk 8 detach` | 恢复独立盘，保留当前修改。扩容、整理、单独迁移、导出或换用旧版管理器前先解除共享。 |

**游戏更新和账号**

- 建议先装好游戏并下载资源，尽量在登录前复制，再分别登录不同账号。复制会带上已有的登录凭据。退出登录只会改动本机的写入层，但游戏服务器可能同时让其他副本的会话失效。
- 一台更新游戏，其他实例仍需各自更新。每台把补丁写进自己的写入层，卸载游戏也不会缩小只读盘。大版本更新后，合计占用可能超过完整复制。对已共享的盘再执行 `share` 只会补建缺失的索引。再次用 `clone --shared` 复制会带上当前写入层，仍沿用原来的只读盘。
- 如果想让新副本共用更新后的资源，先备份，留出一份完整盘的空间和一个空编号。更新好用作模板的实例 8，关机后依次执行 `modavd disk 8 detach` 和 `modavd clone 8 --shared`。旧副本仍用旧盘。确认新副本能启动游戏、登录并恢复进度后，再决定是否删除旧副本。删除旧副本会丢失该副本的登录状态和本地数据，独有的存档不会自动迁入。

**空间和备份**

- 共享期间暂停自动扩容。除副本和临时文件外，复制时还需预留 2 GiB 可用空间。首次转换、文件系统不支持快速复制或解除共享时，可能需要一份完整盘的临时空间。压缩盘建索引和校验时可能要临时展开数据。解除共享或完整复制时，管理器会按展开后可能写入的磁盘块估算空间。Windows 解除共享或完整复制共享实例时，若无法复用相同的只读种子盘，还要临时复制本地原始盘。快照或异常后备链会阻止转换。合并独立盘时只共享同一位置内容相同的 64 KiB 逻辑块。Linux 和 macOS 在支持时还会用写时复制，实际新增占用可能小于文件分配量之和。
- 关停所有实例，一起备份整个 `avd` 目录和 `mas-avd.json`，保留隐藏的 `avd/.modavd-shared`、各实例的 `.modavd-shared.ref`、时间戳和权限。不要手动移动或删除只读盘。用管理器删除实例只移除它自己的引用，确认没有引用后才回收只读盘。
- 备份前对每个共享盘运行 `modavd disk 8 verify-shared`（将 8 换成使用该盘的实例编号）。若提示刚建立索引，再运行一次完成比对。第一次建索引无法发现此前的改动。
- 备份工具和目标文件系统应保留原始修改时间的精度、只读属性和稀疏区间。Linux 上实测可用 `cp -a` 或 GNU tar 的 `--format=pax --sparse`。普通 tar 或 ZIP 可能丢失时间精度或只读属性。
- 恢复后保持所有实例关机，再运行 `verify-shared`。备份中若有写入索引后留下的空暂存目录，不影响校验。若只有修改时间或只读属性变化，管理器会根据原索引核对内容，通过后重新登记时间并恢复只读。若属性已变且没有原索引，请从完好的原盘重新备份并完整恢复。校验无法修复数据，内容不符时请从同一份完好备份整套恢复。

**复制或解除共享中断后**

- 保持实例关机，用当前版本运行 `modavd disk 8 shared` 检查。管理器会根据未完成操作的记录和实际盘头回退或完成切换。切换未完成时不能整理磁盘。若无法安全确认，保留完整目录和隐藏文件，先核对磁盘与备份。不要手工删标记、改权限或移动底盘。
- 源盘先切换为共享盘，再登记副本。如果登记失败，源盘可能仍在共享，按需运行 `modavd disk 8 detach`。遗留的 `.avd` 目录即使未登记也可能仍有数据和共享引用。先核对编号并确认是未完成且不再需要的副本，再用 `modavd delete <i> --yes` 清理。

**验证范围**

- [Windows 11 / NTFS 实测](https://github.com/ModAVD/ModAVDManager/pull/834#issuecomment-8273057428)使用预览版 `1d4a4d1b`、整包自带的 `qemu-img` 2.12.0 和 Android 17 Next Google Play x86_64。共享复制、索引校验、双实例同时开机、写入隔离、重启后数据保留和整包搬家均通过。强制结束 `detach` 后两台仍能开机，重试成功。还验证了最后一个引用移除后回收只读盘，以及目录解除占用后用命令行重试删除。
- Linux x64 的 08 实验版验证过未登录状态下的游戏启动和写入隔离。Linux 上用 `qemu-img` 和临时镜像先删原实例，比对了副本解除共享前后的数据，并确认最后一个引用消失后底盘已回收。
- Wine 下验证了 Windows 版的合成盘操作和删除重试。目录、登记文件或实例清单被占用时，解除占用后可继续删除。
- [Windows 11 / NTFS 后续实测](https://github.com/ModAVD/ModAVDManager/pull/834#issuecomment-8279547054)在 `a92e1a32` 上验证了先删源实例后运行副本，以及强制中断 `clone --shared`、`detach`、`share` 后的数据比对和重试。该版也复现了 256 GB 盘解除共享时耗尽 NTFS 可用空间的问题。
- 改用只读后备文件后，仍需在原生 Windows 上复测 256 GB 盘的空间预留。Windows ReFS、删除重试的图形界面、macOS APFS 上的普通和共享复制、真实断电、游戏跨版本更新和多账号同时登录也待验证。

## 开关机和启动应用

> [!NOTE]
> 没有 `restart` 命令，重启时先执行 `stop`，再执行 `start`。
>
> macOS 默认仅支持无头运行。[绑定 NextDisplay](macos.md#独立窗口) 并通过签名校验后可用 `--window` 和 `window`。macOS 不支持 `stop --force`。

### `start`

**用途**：启动实例，等待 Android 启动及开机后设置完成，并在返回前确认 `/sdcard` 可写（最多再等 60 秒，超时仅告警）。

**语法**：

```text
modavd start <i> [--window | --headless] [--timeout 300] [--no-bridge] [--launch 包名[/Activity]] [--wait]
```

| 参数 | 默认值与说明 |
| --- | --- |
| `--window` / `--headless` | 冷启动默认无头。运行中未指定模式时按原方式接管；带窗口切无头（或经典引擎无头切带窗口）返回 `busy`（退出码 `5`）。新引擎无头运行中可用 `--window` 接上窗口程序。 |
| `--timeout 秒` | 等待 Android 启动上限，默认 `300`。超时或 Ctrl+C 仅停止等待，模拟器继续运行；再次执行 `start` 可接管补完设置。 |
| `--no-bridge` | 仅本次开机跳过自动安装执行桥。 |
| `--launch <目标>` | 就绪后打开指定包名或 `包名/Activity`（仅限字母、数字、下划线和点，不支持 `$` 内部类），并等待其进入前台（最多 30 秒）。 |
| `--wait` | 必须与 `--window`、`--launch` 同时指定，缺少时报退出码 `2`；不支持游戏会话的环境（包括 Windows）在开机前返回 `unsupported`（退出码 `4`）。 |

**返回与退出码注意**：

- 若实例正在关机，会先等待最多 `30` 秒再启动。
- 经典引擎需装/更执行桥时，准备阶段以无头方式完成冷启动，最后一次才按 `--window` 打开窗口。
- `--launch` 打开应用失败不算开机失败（实例保持运行，JSON 信封 `ok` 仍为 `true`），结果位于 `data.app`（`state`：`launched` / `resumed` / `already-running`），退出码按应用错误返回：`app_not_installed`（`3`）、`timeout`（`6`）、`app_launch_failed`（`7`）。

**示例**：

```powershell
modavd start 0 --window
modavd start 0 --headless --launch com.hypergryph.arknights
```

#### 带窗口游戏会话

在 Linux x64 的 X11/XWayland、已绑定 NextDisplay 的 Apple Silicon macOS 中，同时指定 `--window` 和 `--launch` 会先核对窗口并报告游戏会话。Windows 和无头启动应用的行为不变。

旧写法 `modavd play <i> <包名[/Activity]> [--timeout 秒] [--wait]` 仍是 `start <i> --window --launch <包名[/Activity]>` 的兼容别名。

- **窗口**：实例未开机时先开机，已在运行时打开或复用它的窗口。确认不了模拟器窗口时不启动应用，返回 `launch_failed`（退出码 `7`），刚开机的实例会继续运行。
  - Linux x64 需要 Fishtank，以及 X11 或 XWayland，见 [Linux x64 指南](linux.md#实例窗口和图形设置)。
  - macOS 须先[绑定 NextDisplay](macos.md#独立窗口)。
- **启动结果**：应用到前台后，最多再等 5 秒检查游戏窗口是否已绘制。结果在 `data.game.window`，值为 `drawn`、`timeout` 或 `unavailable`。`drawn` 时游戏可能还在加载。
- **`--wait`**：游戏连续 12 秒不在前台、主进程也不在时，才算退出。切到登录页但主进程仍在时会继续等待。按 Ctrl+C 只停止观察，游戏和模拟器继续运行。
- **结束原因**：`data.game.end` 为 `exited`、`stopped`、`rebooted`、`disconnected` 或 `canceled`。启动期间模拟器退出或重启时退出码为 `7`，失去连接为 `6`，取消为 `8`。应用启动失败时，退出码和上面的 `--launch` 一样。
- 同一台实例上，前一个命令还没打开游戏时，再次启动游戏会返回 `busy`（退出码 `5`）。

```sh
./modavd start 3 --window --launch com.example.game/.Main --wait
```

### `launch`

**用途**：在**已运行**的实例上打开指定应用，**绝不开机**（适合自动化脚本避免误重启）。

**语法**：`modavd launch <i> <包名[/Activity]>`

- 实例未运行返回 `unsupported`（退出码 `4`）；正在开关机或设置中返回 `busy`（退出码 `5`）。
- JSON `data` 为 `{instance, app}`，`app` 结构及应用失败退出码与 `start --launch` 一致。

### `stop`

**用途**：安全关机。前台有应用时先按 HOME 等待 2 秒保存，再执行 sync 与 Android 正常关机；失败时退回 sync + kill。Windows 新引擎的 Google Play 实例不靠 adb 也能做这几步（见 [`next_control`](advanced.md)）。

**语法**：

```text
modavd stop <i> [--force] [--cancel-create]
modavd stop --all [--force]
```

| 参数 | 说明 |
| --- | --- |
| `--force` | 跳过正常关机，直接执行 sync 后强杀（Linux 需要 `pidfd_open` / `pidfd_send_signal`）。 |
| `--cancel-create` | 允许中断正在创建的实例（默认拒绝，`--force` 也不能绕过）。 |
| `--all` | 关闭全部运行中与新建中的实例（自动标记 `interrupted_create: true`）。部分失败时 JSON 信封仍为 `ok: true` 并附带 `results` 与 `failed`，退出码取首个失败项。 |

结果中的 `adb_state` 会报告关机前私有 ADB server 中该实例的状态（`device`、`registered`、`recovered`、`offline`、`unknown`、`not_found`、`server_down`）。`system_crashed` 为 `true` 表示关机途中安卓的系统进程崩溃了：数据盘已正常关闭，但系统最后要保存的内容可能不完整。

## 应用与客体工具

### 基础交互

| 命令 | 语法 | 说明 |
| --- | --- | --- |
| `window` | `modavd window <i> show\|hide\|detach` | 显示或隐藏带窗口运行实例的窗口（无头经典实例无窗口；新引擎 `show` 会按需拉起窗口程序）。`detach` 关闭新引擎实例的窗口，实例不关机，继续无头运行。Linux 上没有 `hide`，打开窗口需要 X11 或 XWayland。 |
| `install` | `modavd install <i> <apk> [--new-package 包名]` | 默认执行 `adb install -r`，允许覆盖更新，最长等待 `900` 秒。加 `--new-package com.example.game` 只允许首次安装。管理器先核对 APK 包名，再让安卓用 `-R --pkg` 拒绝覆盖和包名不符的安装。首次安装请直接选择可信来源的单个 APK 文件，不支持指向该文件的符号链接。包名不能证明发布者身份。主机清单或安卓安装会话明确拒绝包名时，`error.details.reason` 为 `package_mismatch`，已有同名应用时为 `package_already_installed`。 |
| `shell` | `modavd shell <i> [--timeout 秒] <命令...>` | 经私有 ADB 执行客体命令。命令以 `-` 开头时先写 `--`；不带 `--json` 时退出码透传客体命令。 |
| `adb` | `modavd adb <i> [--] <adb 参数...>` | 直接透传 `adb -P <私有端口> -s <序列号>`，不输出 JSON 信封，stdin/stdout/stderr 与退出码均为 adb 自身。 |

### 代理、执行桥、商店、KernelSU 与区域

| 命令 | 语法 | 平台 / 引擎与说明 |
| --- | --- | --- |
| `proxy` | `modavd proxy <i> [on\|off\|test] [--server URL\|auto \| --clear] [--add P] [--remove P] [--apps P]` | 仅 Windows：按应用走代理，详见[按应用走代理](instances.md#按应用走代理)。代理不可达时 `test` 返回退出码 `9`。 |
| `bridge` | `modavd bridge <i> install\|uninstall\|verify\|restore\|keep-current\|recover-installer\|keep-stock-installer` | 仅 Windows。经典引擎用于管理执行桥与安装器恢复；新引擎（整包带双库且启用 KernelSU 时）支持 `install\|uninstall\|verify\|restore`。详见[arm64 执行桥](instances.md#arm64-执行桥)。 |
| `playstore` | `modavd playstore <i> install\|uninstall\|status\|gsfid` | 新引擎自带商店（`status` 关机也返回 `built-in`，不支持装卸）。Linux 和 macOS 只支持 `status`。经典引擎操作见 [Google Play 商店](maintenance.md#google-play-商店)。 |
| `gles32` | `modavd gles32 <i> on\|off\|status` | 仅经典引擎（需执行桥）：实验性修改报告的 GLES 版本为 3.2。详见[报告 GLES 3.2](instances.md#报告-gles-32)。 |
| `ksu` | `modavd ksu <i> install\|uninstall [--purge --yes]\|status\|modules\|module install <zip>… [--no-reboot]\|module remove <id> [--no-reboot]` | 仅 Windows 经典引擎（API 34）。详见 [KernelSU](maintenance.md#kernelsu实验)。 |
| `app-root` | `modavd app-root <i> on\|off\|auto\|status` | 仅 Windows 新引擎：管理是否允许向应用授予 root（`auto` 当前等同 `off`）。详见[应用 Root](instances.md#应用-root新引擎)。 |
| `regional` | `modavd regional <i>` | 仅 Windows：分开显示配置值、宿主值与客体当前语言/时区。 |

### 按键方案（`keymap`）

```text
modavd keymap version
modavd keymap validate [--exchange]
modavd keymap capabilities <i>
modavd keymap get <i>
modavd keymap recordings <i>
modavd keymap save-recordings <i> --expect-revision N
modavd keymap save <i> --expect-revision N
modavd keymap import <i> --expect-revision N [--vendor mumu|ldplayer ...] [--allow-partial]
modavd keymap replace <i> --expect-revision N --profile ID
modavd keymap undo-replace <i> --expect-revision N
modavd keymap export <i> [--profile ID]
modavd keymap sources [--vendor ID [--source-install ID [--source-index N]]]
modavd keymap preview-import [<i>] --vendor ID [--width W --height H] --rotation R [--keyboard-layout us-qwerty]
```

命令输出 UTF-8 JSON。`save`、`save-recordings`、原生 `import` 和 `replace` 从标准输入读取 JSON。写入操作必须带 `--expect-revision`，防止并发覆盖。保存录制库时，正文保留 `recordings` 返回的独立版本号，`--expect-revision` 填同一版本号。导入厂商方案还支持 `--source-install`、`--source-index`、`--source-file`、`--source-hash`、`--candidate-hash` 与 `--allow-partial`。交换文件示例、原生宏和升级步骤见[按键方案规范](../protocols/keymap.md)。

### 从模拟器导入游戏

| 命令 | 语法 | 说明 |
| --- | --- | --- |
| `game-sources` | `modavd game-sources [--target N]` | 列出本机 `mumu`、`ldplayer` 实例；指定新引擎目标实例 `--target N` 时一并列出本机经典 `modavd` 实例。 |
| `game-apps` | `modavd game-apps <mumu\|ldplayer\|modavd> <source> [--target N]` | 按需启动源实例并列出第三方应用。 |
| `game-files` | `modavd game-files <mumu\|ldplayer\|modavd> <source> <package> [path] [--target N]` | 浏览游戏公开数据目录。 |
| `import-game` | `modavd import-game <mumu\|ldplayer\|modavd> <source> <target> <package> [--data PATH] [--overwrite]` | 导入 APK、OBB 及所选资源到已开机的目标实例。`--data` 仅用于 `mumu`/`ldplayer`（可重复）；`modavd` 源迁移整个目录。详见[导入游戏](manager.md#导入游戏)。 |

## 磁盘管理

> [!NOTE]
> `disk info` 各平台都能用。`trim`、`compact` 和 `reclaim` 仅适用于 Windows 实例，Apple Silicon macOS 和 Linux x64 未开放。

| 命令 | 语法 | 说明 |
| --- | --- | --- |
| `disk info` | `modavd disk <i> info` | 查看逻辑大小与宿主占用。仅在关机且持有启动锁时运行只读 qcow2 检查，报告写入层已分配空间。独立盘还会估算可回收空间，共享盘省略 `reclaimable_bytes`。不修复镜像。 |
| `disk trim` | `modavd disk <i> trim` | 在线触发一次 `FITRIM`。**成功仅表示请求已返回，不等待或确认客体完成回收**；旧模拟器不支持时返回退出码 `4`。 |
| `disk compact` | `modavd disk <i> compact` | 整理已关机、无快照实例的数据盘。收益不足时跳过重写；校验通过后原子替换，原盘在替换成功前不动。支持 Windows NTFS/ReFS。契约见 [docs/protocols/COMPACT.md](../protocols/COMPACT.md)。 |
| `disk reclaim` | `modavd disk <i> reclaim [--yes]` | 一键回收并整理。关机实例会先无头开机、回收、关机整理后保持关机；在线实例须加 `--yes` 允许关机并在完成后按原模式恢复。无 root 时仅执行整理。 |

如果整理期间无法确认原盘和副本都未变化，ModAVD 会停止替换，并在实例目录中写入 `.cmp.keep` 标记。标记存在时，管理器会保留待核对的 `.cmp` 副本，禁止启动、复制和导出该实例。

实例归档不包含这份副本。请先备份整个实例目录及引用的后备镜像。保留原盘和副本，核对数据后再将标记移出实例目录。无法确认时，请保持关机并联系维护者，避免直接用副本覆盖原盘。

## 检查与诊断

| 命令 | 语法 | 平台与说明 |
| --- | --- | --- |
| `check` | `modavd check [--memory M]` | 开机前检查（路径、组件、模拟器版本、硬件加速、Vulkan、磁盘）。Windows 启用了 `useplatformclock` 时多一项 `clock` 提示，不影响开机。不检查物理内存（`--memory` 仅保留兼容）；未通过也返回 `0`，请看 `ready`。Linux 将 Vulkan 标为未探测（非阻塞）。 |
| `report-config` | `modavd report-config [--no-clipboard]` | 只读输出电脑配置与在线实例已装游戏并复制到剪贴板。支持 Windows、Linux x64 与 Apple Silicon macOS（Linux 上复制需要 `wl-copy` 或 `xclip`）。 |
| `collect-info` | `modavd collect-info [--instance N]… [--out-dir D] [--stage-dir D] [--keep-stage] [--no-explorer] [--bugreport]` | 只读收集日志与配置并打包为 zip。支持 Windows、Linux x64 与 Apple Silicon macOS（`--bugreport` 仅限 Windows）。 |

**`collect-info` 平台差异**：

- **Windows**：默认输出到桌面并用资源管理器选中。收集模拟器、管理器、开机守护及私有 ADB 日志（末尾各 5 MB）、`%TEMP%\adb.log`（末尾 2 MB）、`netsh` 保留 TCP 端口、在线实例近 3 天 dropbox 崩溃/ANR（免 root，每台最多 40 条 / 2 MB / 30 秒）；`--bugreport` 另跑完整系统报告（慢，每台最多 5 分钟）。诊断实例的扩展预算见[诊断模式](manager.md#诊断模式)。`summary.txt` 还会列出与时钟和虚拟化有关的 Windows 启动选项、客体时钟源退回的原因，以及每台实例最近几次的安卓 CPU 占用（取自最新一份 logcat）。发现启用了 `useplatformclock` 时，会附上关闭它的命令。「电脑的 DNS」一节列出每个 DNS 地址、所在网卡和是否正常。「显存」一节列出每块显卡的专用显存、共享显存和已用量，以及驱动给 Vulkan 程序的内存上限。
  - 窗口关了、实例还在运行时，可以查看 ZIP 里的 `logs/mas_<编号>-window.log`。每个选中的实例只收当前窗口日志的末尾，最多 256 KiB，不收轮转备份。日志可能包含本机路径和之前启动时的记录。分享问题包前，请检查包内每份窗口日志的全部内容，必要时从 ZIP 中移除相应的日志文件。
  - 如果收进问题包的模拟器日志明确报告 Vulkan 宿主内存分配失败、设备内存分配失败或设备丢失，`summary.txt` 会按日志文件列出相应的 Vulkan 错误名。每类错误在同一文件里只列一次。摘要未列出某种错误，不代表它没有发生。摘要不统计发生次数，也不能用来判断退出原因。
- **Apple Silicon macOS**：收集硬件、macOS、HVF、Metal 和组件版本、白名单配置及最多 8 份模拟器日志（单份 ≤ 2 MiB、总文本 ≤ 20 MiB），自动脱敏常见凭据、路径与设备标识；不收集截图、系统转储或其他应用日志。
- **Linux x64**：范围、上限和脱敏与 macOS 相同，硬件部分是发行版、内核、CPU、内存、KVM 能否使用、显卡型号编号和驱动、桌面会话类型。默认放到桌面文件夹，没有桌面文件夹时放到用户目录；有 `xdg-open` 时打开所在文件夹。
- 中断取消（Ctrl+C）会删除未完成的 ZIP 并清理暂存目录（`--keep-stage` 会保留暂存目录）。

## 组件与更新

### `components`

```text
modavd components [status [--engine classic|next]]
modavd components source [auto|googledownloads_cn|tencent|google]
modavd components fetch [--engine next] [--accept-license]
                        [--mirror ID] [--mirror-url URL] [--keep-downloads]
                        [--connect-timeout S] [--stall-timeout S] [--manifest-timeout S]
modavd components fetch --kernelsu
modavd components fetch --frame-generation fsr|xess|dlss [--accept-license]
modavd components import-playstore <文件或文件夹>…
modavd components import-ksu <文件或文件夹>… [--lkm-sha256 SHA256]
modavd components prune-legacy [--yes]
```

- **普通 Google 组件下载**：Windows 和 Apple Silicon macOS 原生构建使用 `fetch` 或 `fetch --engine next` 下载 adb 和 Android 17 Google Play 镜像。Linux 仅提供 `components status` 检查，需要[手动准备 SDK](linux.md#准备根目录和-sdk)。`import-playstore`、`import-ksu` 和 `prune-legacy` 仅用于 Windows。
- **KernelSU 组件下载（`fetch --kernelsu`）**：仅用于 **Windows x64 Android 14（API 34）经典引擎**，**必须独立使用**，不能与 `--engine`、`--accept-license`、`--mirror`、`--mirror-url`、`--keep-downloads`、`--play-store` 等任何其他 `fetch` 选项组合（否则返回 `usage`，退出码 `2`）。Android 17（API 37）新引擎的 KernelSU 随 ModAVD 整包提供，不通过该命令下载。
- **补帧组件下载（`fetch --frame-generation`）**：测试功能，仅 Windows 新引擎，同样**必须独立使用**。从 AMD、Intel 或 NVIDIA 的官方 GitHub 发布下载，逐个核对大小和 SHA-256，放在 `sdk\framegen`，更新 ModAVD 时保留。下载前先显示厂商的许可协议，输入 `y` 同意才继续；只有 `--accept-license` 可以一起用，表示已经看过并同意。使用 `--json` 下载时，缺少 `--accept-license` 会在联网前返回 `usage`（退出码 `2`）。协议和文件存在一起。 同一份固定校验信息的补帧组件下载中断后可以接着下载，重开 ModAVD 后再次下载仍需同意当前许可协议。

说明、平台差异、镜像规则与退出码见[补全 Google 组件](maintenance.md#补全-google-组件)、[Google Play 商店](maintenance.md#google-play-商店)与 [KernelSU](maintenance.md#kernelsu实验)。

### `update`

```text
modavd update [status|check|prepare|install|recover]
              [--source github|mirrorchyan] [--channel stable|beta] [--cdk-dpapi BASE64] [--automas-version V]
              [--package ZIP --sha256 HEX]
```

`--package` 和 `--sha256` 只用于 macOS 的[本地更新包](../macos/MACOS.md)。`--after-pid`、`--reopen`、`--reopen-arg`、`--handoff-id` 仅供管理器内部交接 `install` 使用。Linux 上只有 `status`、`check` 和 `--channel`，安装在[管理器里](maintenance.md#linux-整包)做。详见[更新 ModAVD](maintenance.md#更新-modavd)。

## 机读输出与状态契约

### `--json` 信封与日志流

- **stdout**：有且仅有一行 JSON：
  - 成功：`{"ok":true,"data":…}`
  - 失败：`{"ok":false,"error":{"code","message","advice","details","output"}}`（`advice` / `details` / `output` / `data` 为空时省略）
- **stderr**：NDJSON 日志流，每行一个 `{"time","level","msg"}` 对象（`update`、`import-game` 等可能附带 `progress` 字段）。调用方须容忍未知键，切勿将 stderr 并入 stdout。
- **协议版本**：`modavd version --json` 返回的 `protocol` 当前为 `2`（仅在删除命令/字段或改变含义时递增）。
- **端口字段**：请直接读取 `list` / `check` 的 `port_base` 以及 `status` / `info` / `list` 的 `serial`、`adb_address`、`ports`，不要自行按 `20000 + 10 × i` 计算。

`error.output` 是原始日志或命令输出字符串。普通文本模式把它另起一段列在「详细信息」下。

### `error.details` 常见键

`details` 为可选字符串映射（`map[string]string`），管理器 HTTP 响应和失败任务保留同一结构，MCP `isError` 文本会包含一行 `error.details: {…}`。

| 键 | 常见值与含义 |
| --- | --- |
| `reason` | 细分 `busy`：`running`、`locked`、`starting`、`stopping`、`window_mismatch`、`port_in_use`、`port_other_root`；细分 `start`/`create` 失败：`hypervisor_access_denied`（WHPX `hr=80070005`，通常由反作弊或安全软件阻止）、`graphics_driver_too_old`（显卡驱动低于引擎的最低要求，另有 `graphics_card`、`driver_current`、`driver_required`）、`graphics_card_too_old`（这张显卡的最新驱动也达不到要求）、`adb_unavailable`（Android 已开机并在运行，只是 adb 连不上，错误码是 `timeout`，`start` 失败时实例照常运行）；其他如 `installer_unsafe`、`gles32_no_bridge`、`no_bridge`、`playstore_files_missing`、`no_gsf_id`、`unknown_file`、`mismatch`、`incomplete`。 |
| `lock` | 当 `reason=locked` 时指明锁类别：`start`、`stop`、`boot`、`bridge`、`create`、`guest`、`disk`、`metadata`、`config`。 |
| `instance_status` / `qemu_running` | `start` 或 `create` 失败时的状态快照（`qemu_running` 为 `"true"` / `"false"` / `"unknown"`）。 |
| `instance_exists` | `create` 失败后该编号是否存在残留文件或元数据（可能来自别的创建，不要据此自动删除）。 |
| `boot_diag_dir` | 开机失败时保存客体现场的目录（`logs\mas_<i>-<时间>-bootfail\`，每台保留最新 3 个，限时 30 秒收集）。 |
| `overlay_backup_dir` | 应用安装器离线恢复备份系统覆盖层的目录。 |

### 开机状态（`online`）

- 仅当 Android 启动完成**且**本次开机后设置（补丁、调优、输入法、首次初始化、`/sdcard` 可写检查）全部完成后，`status` 才变为 `online`；中间过程保持 `starting`，通过 `setup_step`（`boot`、`vulkan_fix`、`tune`、`ime`、`first_boot`、`sdcard`、`bridge`、`bridge-restart`）和 `setup_progress`（`0–100`）报告进度。
- 等待开机后设置最长 `60` 秒：到期后状态转为 `online` 并继续后台完成，同时在 `setup_unfinished` 中标注未完成步骤。
- 非 `modavd` 启动或启动命令被中途结束的模拟器，Android 开完即视为 `online`。
- `adb_unavailable` 为 `true` 表示 Android 在运行，但 adb 连不上，`status` 仍是 `online`。画面照常显示，管理器的放大预览和手机访问仍可触摸，但 `shell`、`install`、`launch` 等走 adb 的命令会失败。画面方向要经 adb 读取，这时保持断开前的方向：应用转屏后画面可能是横着的，点击位置仍然准确。较早版本的实例窗口此时点不动。仅 Windows 新引擎、数据不加密并开着 [`next_control`](advanced.md) 的 Google Play 实例会报告；adb 正常时没有这个字段。这类实例开机时，如果 Android 已开好而 adb 一直连不上，`start` 约 `30` 秒后以 `timeout` 结束（`error.details.reason` 是 `adb_unavailable`），实例继续运行。设了按应用代理而还没来得及确认的，`setup_unfinished` 是 `tune`。
- 执行桥重启阶段（`bridge-restart`）内，来自其他调用方的 `stop`（含 `--force`）返回 `busy`（`reason: starting`）。
- Windows 带窗口开机时会通过内部子进程（`__bootoverlay`）在模拟器窗口上覆盖开机进度画面，直到达到 `online` 或超过 60 秒上限后自动恢复窗口交互。

### 新建进度

- `create` 在初始化期间将 `status` 与 `busy` 均置为 `creating`，`creation_progress` 为 `0–100`（按完成步骤计算）。此时常规 `start`/`set`/`delete`/`stop` 均报忙（退出码 `5`），需显式 `stop <i> --cancel-create` 中断。
- 失败或中断后 `status` 为 `create_failed`，`creation_error` 与 `creation_log` 记录原因与日志；可通过 `create --resume N` 重试或 `delete N --yes` 删除。
- `creation` 字段取值：`""`、`creating`、`failed`。

## 退出码与错误码

### 退出码

| 退出码 | 含义 | 常见错误码（`error.code`） |
| --- | --- | --- |
| `0` | 成功 | — |
| `1` | 内部错误 | `internal`、`metadata_unreadable`、`not_implemented` |
| `2` | 用法或参数错误 / 未同意许可协议 | `usage`、`invalid_argument`、`license_declined` |
| `3` | 实例不存在 / 应用未安装 | `not_found`、`app_not_installed` |
| `4` | 根目录未就绪 / 检查未通过 / 不支持 | `not_ready`、`precheck_failed`、`unsupported` |
| `5` | 实例忙 / 已存在 / 端口被占 | `busy`、`already_exists`、`port_conflict` |
| `6` | 超时 | `timeout` |
| `7` | 启动失败 / 应用启动失败 | `launch_failed`、`app_launch_failed` |
| `8` | 已取消（Ctrl+C 或 MCP 取消） | `canceled` |
| `9` | 下载/更新不可用、校验失败或代理不可达 | `update_unavailable`、`update_rejected`、`components_unavailable`、`components_rejected`、`proxy_unavailable` |
| `10` | 宿主机内存不足 | `insufficient_memory` |

**特殊退出码规则**：

- `shell` 不带 `--json` 时返回客体命令自身的退出码。
- `adb` 直接返回 `adb` 自身的退出码。
- `start --launch` 与 `launch` 在应用未打开时信封仍为 `ok: true`，退出码为 `3` / `6` / `7`。
- `bridge`、`playstore`、`gles32` 不带 `--json` 且最终状态与请求不符时返回 `1`。
- `stop --all` 或批量 `create` / `delete` 部分失败时，退出码为首个失败项的退出码。
