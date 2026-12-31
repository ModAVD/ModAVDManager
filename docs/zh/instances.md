# 实例设置

**简体中文** | [English](../en/instances.md) · [返回首页](../../README.md) · [文档目录](README.md)

常用设置可在图形管理器中修改，也可通过命令行的 [`create` 和 `set`](cli.md#实例生命周期) 指定。需要手动编辑 `modavd.toml` 的高级开关见[高级设置](advanced.md#modavdtoml)。

## 分辨率和 DPI

新建默认 `1080p`，可选择预设或输入自定义宽高。

| 预设 | 分辨率 | 默认 DPI | 说明 |
| --- | --- | --- | --- |
| `1080` | `1920×1080` | `280` | 新建默认值 |
| `720` | `1280×720` | `240` | 资源占用更低 |

在新建或实例设置的「分辨率」中选「自定义」，也可运行 `modavd create --resolution 1600x900` 或 `modavd set 0 --resolution 1600x900`。宽高均为 160 到 4096 的偶数，宽度不小于高度。竖屏请改方向。自动 DPI 在短边不超过 720 像素时为 240，超过时为 280。

修改在下次冷启动生效。单独改 DPI 或方向会保留分辨率。已有实例的有效宽高会保留，包括旧的纵向画布。宽高缺失或无效时沿用 720p 回退规则。换回旧管理器前，可运行 `modavd set 0 --resolution 1080 --dpi auto` 恢复预设。

- 自定义宽高保存在实例的 [`modavd.toml`](advanced.md#modavdtoml)（`[emulator]` 下的 `resolution`），也可以直接改这个文件。每次开机前，管理器把宽高写入模拟器读取的 `config.ini`，不在运行时用 `wm size` 或 `wm density` 覆盖。
- **DPI 选项**：可选择 `160`、`240`、`280`、`320`、`400`、`480` 或 `--dpi auto`（跟随分辨率）。管理器切换预设时会同步重置 DPI 为该档默认值，从预设改成自定义时改为自动，手选过的其他 DPI 会保留；CLI `--dpi` 与 MCP `dpi` 在单独修改分辨率时保留原有 DPI。
- **屏幕方向**：默认横屏（`landscape`），可改为竖屏（`--orientation portrait`）。画布仍保持横向，`config.ini` 的 `hw.initialOrientation` 设为 `portrait`，开机后由 Android 旋转为竖屏。MAA 等自动化任务需要横屏。
- **AUTO-MAS 兼容性**：AUTO-MAS 当前优先调用包内 CLI，可保留所选分辨率；缺少可用 CLI 的旧根目录会回退到固定 720p 的 Python 启动路径。

## CPU、内存和帧率

不同引擎的可选范围不同（详见 [CLI：引擎资源限制](cli.md#引擎资源限制)）：

- **经典引擎**：内存 `3 / 4 / 5 / 6 / 8 GB`，核数 `2 / 4 / 6`，帧率 `15 / 30 / 60`（默认 `60`；`30` 适合锁 30 帧游戏，帧间隔最匀；`15` 仅适合挂机，整机为 15 帧）。传入其他帧率不报错，会向下取整到最近档位（高于 60 取 60）。
- **新引擎（Android 17）**：内存 `1024–8192 MB` 任意整数，核数 `1–6` 任意整数，目标刷新率预设 `15 / 30 / 60 / 75 / 90 / 100 / 120 / 144 / 165 / 180 / 200 / 240 / 280 / 300 / 360 / 480 / 500 Hz`（默认 `6` 核、`6144 MB`、`60 Hz`）。已保存的 `1–1000 Hz` 旧值保持不变直到主动改档。游戏锁帧时，建议将刷新率设为锁帧上限的整数倍。

### 单 CCD 绑核

Windows 和 Linux x64 新引擎在 AMD 主机上识别出至少两组完整的共享三级缓存后，可在实例的性能设置中选择「单 CCD 绑核」。Windows 要求所有逻辑处理器在同一个处理器组内，Linux 要求在线 CPU 编号均在 0–1023 范围内。最多支持 64 组。组号按各组首个逻辑处理器排序，换电脑后请重新核对。组号可能与固件或内核中的缓存编号不同。

- **默认调度**（`auto`）沿用开机调度。Linux 交给系统调度。Windows 主机的三级缓存大小不同时，管理器可能把整个 QEMU 进程放进一组。从默认改到其他选项、或切回默认时，请关机再启动。
- **自动均衡**（`balanced`）只调度本实例的虚拟核线程（Windows 用 WHPX，Linux 用 KVM）。管理器扣除本组内这些线程的用量后比较负载。另一组连续三次低至少 15 个百分点、且当前组已使用至少 30 秒才切换。负载相同时优先考虑较大缓存。
- **指定组号**（如 `0`）只把虚拟核线程限制在这一组，渲染和音频线程保持原样。**关闭绑核**（`off`）交给系统调度。切换这三种模式通常几秒内生效。管理器只恢复仍由它控制的线程，不扩大外部工具限定的范围。

运行核数超过单组容量时保留选择，不强行绑核。打开实例详情或运行 `modavd info 4 --json`（把 4 换成实例编号），核对 `ccd.active` 和 `ccd.workers`。只有保存值不代表已生效。无法确认全部虚拟核线程、权限不足或外部工具接管时，请检查宿主限制，必要时关机重启实例。恢复原策略可运行 `modavd set 4 --ccd-affinity auto` 后冷启动。

## 实例存放位置

Windows 新引擎新建或复制时，可以在「实例存放位置」填入整包外已有本地文件夹的绝对路径，也可以在命令行给 `create` 或 `clone` 加 `--storage-dir DIR`。使用本机 NTFS 或 ReFS 固定磁盘上的普通文件夹，不能选在任何一份 ModAVD 整包内，路径中也不能有符号链接或目录联接。建议使用英文路径，部分版本的磁盘工具无法打开含中文的路径。留空时仍使用整包的 `avd` 文件夹。批量新建共用所选的父文件夹，每台实例单独创建 `mas_<编号>.avd`。自动分配编号时会跳过所选位置已有的同名文件或文件夹。手动指定已占用的编号会报错，已有数据不会被覆盖。

**当前版本的 Windows 模拟器窗口无法使用或编辑外部实例的按键映射。** 需要按键映射时，请使用默认位置。

打开模拟器窗口时，管理器会在外部的 `mas_<编号>.avd` 旁临时创建同名的 `mas_<编号>.ini`，窗口启动后会清理它。若开窗时管理器异常退出，下一次会核对同名文件。只有内容完全一致、无链接且未被写入的普通文件才会被只读复用。管理器会保留已有文件。无法核对时，实例仍可在后台运行，请按错误详情中的路径检查该文件。

「电脑检查」显示整包默认位置所在盘的剩余空间。若只有该盘空间不足，仍可在另一块盘上新建或启动实例。外部目录所在盘至少要有 8 GiB 可用空间，无法读取剩余空间时也会停止新建或开机。

自动扩盘的实例分布在多个盘上时，管理器按盘符分别提醒空间不足。同一盘上的多台实例共用一条提醒，点「知道了」不会隐藏其他盘的提醒。

程序、系统镜像和实例登记仍留在整包中。请保留原路径，不要手动移动整包、实例或登记文件。临时断盘时，编号会保留，请重新连接并恢复原盘符。若改过整包路径或通过目录联接打开了整包，请从原路径打开 ModAVD。

**换回不支持外部存放位置的旧版管理器后，外部实例不会显示。请勿按旧版提示清理该编号的残留文件。** 清掉登记后，即使换回新版，实例也可能一直不可用。

如果磁盘已损坏或格式化，确认不再需要该实例时，可在不可用的实例上选择「移除登记」并单独确认，或运行 `modavd forget-storage <编号> --yes`。这会释放编号，外部文件夹及其数据保持原样。**移除后，即使原磁盘重新接入，实例也不会自动恢复。** 登记损坏或实例仍在使用时，管理器会拒绝操作。

删除实例会删除它自己的数据子文件夹，请先备份。删除中断后，已经删除的文件无法恢复。

- 如果显示「删除未完成」，请关闭占用该文件夹的程序或终端，再点「继续删除」，也可以重试 `modavd delete <编号> --yes`。
- 如果空文件夹或它的上级目录已经不存在，确认不再需要后可选「移除登记」。
- 复制中断时，如果目标盘仍在，先核对目标编号，再用 `modavd delete <目标编号> --yes` 清理未完成的副本。如果目标盘已丢失，只留下本地登记，也可以选择「移除登记」。

已有实例可先关机再复制到另一块盘，副本使用新编号。先确认副本可用，再决定是否保留原实例。两台实例会共用相同的设备标识，复制也会带上登录状态。导出实例时不会保存本机的存放路径，导入时会在整包的 `avd` 文件夹中新建实例。

在 Windows 上，管理器会在复制每个稀疏文件前将待写入的数据保存到磁盘。如果稀疏文件只读、其他程序阻止写入或保存失败，复制会停止。请保留原实例，检查文件权限和占用情况后重试。

## 数据盘

新建时可选 `--data-gb auto|N`。以下开机扩盘、修改已有磁盘和离线整理说明针对 Windows；扩容保留游戏数据，不支持缩盘。

| 模式 | 初始与上限 | 宿主占用与提醒 | 存储字段 |
| --- | --- | --- | --- |
| 自动扩盘（`auto`，默认） | 一开始即为 `256 GB` | 按实际写入增长（比 64 GB 盘一次性多占约 1 GB 文件系统结构）。宿主盘剩余不足 `20 GB` 时，`status`、`info` 和管理器悬停提示会告警。 | `mas-avd.json` 的 `dataDiskMode: "auto"` |
| 指定大小（`16–512 GB`） | 按指定容量 | 不自动扩容。客体剩余不足 `5 GB` 或 `10%` 时（每次开机读取一次）会告警并给出扩容命令。 | `dataDiskMode: "manual"`、`config.ini` 的 `disk.dataPartition.size` |

- 未写入 `dataDiskMode` 的经典旧实例按 `auto` 处理，下次开机前扩至 256 GB 并在线扩文件系统。早期以 16 GB 及以下创建的磁盘，在线扩容可能受限于约 `30.375 GB`（并非所有盘的上限）；检测到限制后不会反复尝试扩容，如需重试请关机后重新执行 `set <i> --data-gb N` 或 `set <i> --data-gb auto`。
- **Windows 新引擎（Android 17）**：须保留 KernelSU 开启并在关机后修改容量或模式。扩盘需要 NTFS 或 ReFS 及临时覆盖层空间；保存时与下次开机时均会预检。若仅扩容失败且原盘完好，实例按原容量正常开机并报告待扩容原因，可将目标改回实际容量（不会缩盘）。已有固定容量实例不会自动切回自动扩盘。
- **Apple Silicon macOS / Linux x64**：Next 可以用 `disk info` 查看磁盘占用，暂不支持 `compact`、`trim` 或 `reclaim`。

磁盘用量、回收和整理的区别见[命令行：磁盘管理](cli.md#磁盘管理)。

## 声音

通过 `set <i> --sound always|window|off` 设置，下次开机生效（带声卡会增加少量 CPU 开销）：

- `off`：不挂载声卡。旧版本创建、没有设置过声音的实例也是这一项。
- `window`（新实例默认）：仅带窗口开机时开启声音；无头开机（如 AUTO-MAS、脚本）不挂载声卡。
- `always`（兼容旧值 `on`）：带窗口和无头开机均开启声音。

配置保存在 `mas-avd.json` 的 `instances.<i>.sound`（旧布尔值 `true`/`false` 分别按 `always`/`off` 读取）。

## 应用保活

通过管理器实例设置、CLI `--app-keepalive on|off` 或 MCP `app_keepalive` 配置，下次开机生效。

- `off`（默认）：第三方应用连续离开前台满 `60` 秒后由 ModAVD 结束（中途切回会取消计时）。桌面、当前输入法、系统应用和 Google 服务豁免。
- `on`：保留后台应用。

配置保存在 `mas-avd.json` 的 `instances.<i>.appKeepalive`（缺失时按关闭处理）。

## 按应用走代理

通过客体 root 守护进程 `modavd-proxyd`（随宿主程序嵌入，基于 uid 策略路由和透明代理）仅代理指定包名列表的流量，其余应用直连。应用和系统均不会看到 VPN。

```powershell
modavd proxy 0                                   # 查看状态与配置
modavd proxy 0 on --server auto                  # 开启并自动探测宿主代理
modavd proxy 0 --add com.example.game            # 添加应用
modavd proxy 0 --remove com.example.game         # 移除应用
modavd proxy 0 --apps com.a,com.b                # 替换整个名单（"" 清空）
modavd proxy 0 --clear                           # 清空代理地址并关闭（保留名单）
modavd proxy 0 off                               # 关闭（保留地址与名单）
modavd proxy 0 test                              # 在宿主机探测当前代理
```

- **地址格式**：`socks5://IP:端口` 或 `http://IP:端口`（仅支持 IPv4 和 `localhost`）。`127.0.0.1` / `localhost` 会自动改写为客体访问宿主用的 `10.0.2.2`；省略协议时会在宿主机自动探测。
- **`auto` 探测顺序**：环境变量 `ALL_PROXY`、`HTTPS_PROXY`、`HTTP_PROXY` → Windows「Internet 选项」手动代理（`socks=` 优先）。首次 `on` 未给地址时按 `auto` 处理。
- **协议差异**：代理软件混合端口（如 Clash 的 `7890` / `7897`）通常识别为 SOCKS5，可转发 TCP、UDP 和 DNS；HTTP 代理仅转发 TCP 和 DNS，名单内应用的 UDP 不通。
- **断网保护与 DNS**：**代理不可达时名单内应用直接断网**，不会回退直连；DNS 经代理以 TCP 查询 `1.1.1.1`，并阻断名单内应用的 IPv6。
- **名单上限与 Google 登录**：最多 `64` 个包名。海外游戏使用 Google 登录时，请将 `com.google.android.gms` 一并加入名单。
- **生效时机**：在线修改立即生效（`applied: "now"`），关机修改下次经 `modavd`、MCP 或管理器开机时生效（`applied: "next_boot"`）。客体自行重启后由开机守护恢复。不经过 `modavd` 直接启动的实例不会自动挂规则。
- **存储与诊断**：保存在 `mas-avd.json` 的 `instances.<i>.appProxy`（删除实例时同步清理）；`collect-info` 会为在线且已配置的实例收集守护进程状态和日志末尾 200 行。在 PowerShell 中清空地址请优先使用 `--clear`（避免空字符串参数被吞掉）。

## 语言和时区（Windows）

新实例在创建后的首次开机时，默认按当前 Windows 用户界面语言和系统时区各设置**一次**。此后由 Android 自行管理（系统设置内的修改会在后续开机中保留；时区保留需要带相应补丁的模拟器）。

图形界面不提供这两项，可通过 CLI 指定或要求下次冷启动重新应用一次：

```powershell
modavd create --language host --timezone host
modavd set 0 --language en-US --timezone Asia/Shanghai
modavd set 0 --language host --timezone host
modavd regional 0 --json
```

| 参数 | 可选值与含义 |
| --- | --- |
| `--language` | `host`（按当前宿主界面语言）、`preserve`（保持 Android 语言并取消待应用请求）或 `zh-CN` / `en-US` 等语言标识。 |
| `--timezone` | `host`（按本次开机时宿主时区）、`preserve`（不传时区；Windows 上模拟器无法读取宿主时区时会使用 GMT）或 IANA 时区名（`UTC` 会转为 `Etc/UTC`）。 |

- **既有实例**：没有 `instances.<i>.regional` 的旧实例视作已设置，升级后不会改动其时区。切换时区可能影响游戏每日刷新时间。
- **实现说明**：Windows 时区通过 `GetDynamicTimeZoneInformation` 读取键名，并按 [CLDR 49 world defaults](https://github.com/unicode-org/cldr/blob/release-49/common/supplemental/windowsZones.xml) 映射为 IANA；若无法识别则告警并跳过传递。若新建或显式选 `host` 时无法读取宿主界面语言，命令会在写入实例前报错。
- **查询区分**：`modavd regional <i>` 会分开展示配置值、上次设置值、待应用值与客体当前值；关机或客体不可达时不会把配置当作当前值。

## arm64 执行桥

执行桥仅对名单内的游戏生效（其他应用仍走默认转译层），详情见 [modavd.toml 中的 `bridge_games`](advanced.md#游戏名单与客体库补丁)。

- **Windows 经典引擎**：默认自动安装于实例自身的 system / vendor 覆盖层（需要 0.36 及以上模拟器）。已有实例执行 `modavd bridge <i> uninstall` 会将 `instances.<i>.bridge` 设为 `false`，不再自动安装；`start --no-bridge` 仅跳过本次。
- **Windows 新引擎（Android 17）**：Google Play 实例默认不使用经典执行桥；仅当整包包含新引擎双库且启用 KernelSU 时，才可在关机后通过 `modavd bridge <i> install|uninstall` 显式管理（`verify` 只读检查，`restore` 恢复原厂转译入口）。
- **macOS / Linux**：不适用。

### 自动安装、更新与备份（经典引擎）

- 每次通过 `modavd`、MCP 或管理器**启动**模拟器时（接管已运行实例时不触发），会自动检查执行桥是否缺失或载荷已更新；若需安装/更新，会在开机后设置完成且无前台应用/APK 安装时执行关机和冷启动（更新通常 1 次，首次安装 1–2 次）。
- 首次检查旧实例或载荷变更前，管理器会临时备份系统覆盖层（空间不足则暂缓）。若安装脚本异常退出且无法确认未改动文件，下次正常开机将先还原备份并重试一次。
- **迁移根目录前**：先在原位置用新版管理器或 `modavd start` 将已装桥实例各冷启动一次并关机，连同实例目录内的 `modavd-bridge-backings.json` 整体迁移。
- **状态值**：`info` / `list` / `status` 的 `bridge` 字段可为 `off`、`pending`、`installed` 或 `unknown`；安装/更新期间 `busy` 为 `bridging`。

### 故障恢复

- **冷启动中断**：若文件已装好但因端口冲突、WHPX 拒绝访问等原因未能完成冷启动，排除问题后直接再执行 `modavd start <i>`，管理器会核对新版本而不重复安装。
- **回退旧覆盖层**：仍无法启动时，正常关机后，在实例设置中打开「执行桥」，点击「恢复并开机」，或运行 `modavd bridge <i> restore`。该操作保留应用数据、Play 商店和 GLES 设置；恢复成功后会跳过当前载荷，直至下次载荷更新。
- **备份丢失时**：先自行备份实例；确认保留当前覆盖层时，关机后执行 `modavd bridge <i> keep-current`。命令会带窗口开机，仅在执行桥与完整新/旧版本一致时清理恢复记录与临时备份。

### 恢复应用安装器

- 若报错含 `error.details.reason=installer_unsafe`：
  - **实例仍在运行**：保持运行，执行 `modavd bridge <i> recover-installer` 尝试原地恢复（保留执行桥和其他覆盖层改动）。新建失败实例恢复成功后可用 `modavd create --resume <i>` 继续。
  - **实例已重启或无法通过 ADB 访问**：先执行 `modavd stop <i>` 关机，再运行 `modavd bridge <i> recover-installer`。命令会把 `system.img.qcow2`、`vendor.img.qcow2` 和 `modavd-writable-system` 移至该实例的 `modavd-installerx-backups`（保留用户数据盘），开机验证原版安装器后正常关机。
- 恢复原版系统后，请重新检查并按需重装执行桥、Google Play 商店或 GLES 3.2 设置；确认无误后可删除命令报告的备份目录（删除实例也会一并删除）。
- 已有实例如需长期保留原版安装器，请关机并备份旧覆盖层后执行 `modavd bridge <i> keep-stock-installer`。

## 报告 GLES 3.2

实验功能（仅限已安装执行桥的经典引擎实例）：

- 部分游戏在清单中声明要求 GLES 3.2，Play 商店会因 ModAVD 报告 `3.1` 而判定不兼容。执行 `modavd gles32 <i> on` 会修改覆盖层中的 `/vendor/build.prop`，将 `ro.opengles.version` 改为 `196610`（3.2）。
- **风险提示**：仅修改报告的版本号，实际渲染仍是 OpenGL ES `3.1`。走 Vulkan 的游戏可以运行，但真正依赖 GLES 3.2 渲染的应用可能安装成功却无法启动。
- **前置与限制**：无执行桥会报 `not_ready`（`reason: gles32_no_bridge`）；开启时无法执行 `bridge <i> uninstall`，需先 `gles32 <i> off`。`on` / `off` 会冷启动一次并核对结果。
- **商店缓存**：已安装 Google Play 商店时，需进入实例的 **设置 → 应用 → Google Play 商店 → 存储** 清除数据（不会退出账号），商店才会重新判定兼容性。

配置记录在 `instances.<i>.gles32`，也可在管理器的实例设置中打开「OpenGL ES 版本」更改。

## 应用 Root（新引擎）

Windows 新引擎（Android 17 Google Play）默认开启 KernelSU 以向 `adb shell` 提供 root，但默认不向任何应用授予 root 权限。

- 使用 `modavd app-root <i> on|off|auto|status`（`auto` 当前等同于 `off`），或在实例 `modavd.toml` 的 `[guest]` 段设置 `next_app_root = true|false`。
- `on` 会安装 KernelSU 官方管理应用，由用户决定授权哪些应用；`off` 会卸载管理应用、清除授权并重启。关机时修改，下次开机生效。
- 也可在管理器的实例设置中打开「应用 root 权限」更改；实例运行时还会显示 KernelSU 应用是否已安装。

> [!WARNING]
> 获得 root 的应用可读写整台实例的数据，部分游戏会检测 KernelSU 管理应用并拒绝运行或处罚账号。

## 应用安装器（新引擎）

在 Windows 新引擎（Android 17 Google Play）的实例里打开 APK 或卸载应用时，弹出的界面来自系统的应用安装器。可以用安卓自带的，也可以用整包附带的 [InstallerX-Revived](https://github.com/wxxsfxyzm/InstallerX-Revived)，它还能安装 XAPK、APKS 和 APKM。

| 实例 | 应用安装器 |
| --- | --- |
| 新建的 | InstallerX，从第一次开机起。用 `create --stock-installer` 新建时是安卓自带的 |
| 更新 ModAVD 前就有的、导入的 | 安卓自带，需要时自己换 |
| 关闭了 KernelSU（`next_kernelsu = "off"`）的，或整包里没有 InstallerX 时 | 安卓自带 |

- **更换**：在实例设置的「系统」中修改「应用安装器」，或运行 `modavd set <i> --next-installer installerx|stock`。选择保存在 `modavd.toml` 的 `[guest] next_installer`，下次冷启动生效。第一次换成 InstallerX 会多重启一次。
- **换回安卓自带的**：下次冷启动时卸载 InstallerX，它自己的设置一并删除，已经安装的应用不受影响。更换前就由你自己装在实例里的 InstallerX 会保留。
- **更新**：更新整包不会改动实例里的 InstallerX。想换成整包里的版本，再运行一次 `modavd set <i> --next-installer installerx`，下次冷启动时更新。InstallerX 也可以在应用内自己更新。只有整包换了系统镜像、实例里的 InstallerX 模块不支持它时才会自动换成整包里的：开机时多重启一次，InstallerX 自己的设置恢复默认。
- **不经过它的安装方式**：Play 商店、`adb install`、管理器的「安装 APK」和导入游戏，用哪个安装器都一样。
- **安卓因 InstallerX 开不了机时**：系统进程反复崩溃会在同一次开机里自动换回安卓自带的安装器；开机卡住超过 90 秒的，下次开机换回。之后不再自动重试，重新选择 InstallerX 才会再试。`modavd info <i>` 和实例设置会写明当前用的是哪个、为什么。
- **开机途中被关掉时**：连续三次都没有开完机就被关掉（手动关机、强制关机、断电）的，下一次开机先用安卓自带的安装器，再下一次恢复使用 InstallerX，它自己的设置恢复默认。
- **在 KernelSU 里停用了 InstallerX 模块时**：开机后用安卓自带的安装器。重新选择 InstallerX 会启用它，下次冷启动生效。
- **复制和导出**：副本和原实例一样。导出的归档不含 `modavd.toml`，导入后是安卓自带的，需要时重新选择。
- **退回旧版 ModAVD**：旧版不认识这个设置，开机时用安卓自带的安装器，InstallerX 自己的设置会被安卓删除。更新回新版后会继续用 InstallerX。

> [!NOTE]
> InstallerX 26.09 没有 Google 开发者验证的确认界面。安装的应用没有通过验证时，它只显示「未知错误」。这时可以改用管理器的「安装 APK」。
