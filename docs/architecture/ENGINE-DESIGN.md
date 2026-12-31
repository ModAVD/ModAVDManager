# 按实例选引擎：设计稿（B1）

> **适用范围**　本文保留了 [#576](https://github.com/ModAVD/ModAVD/issues/576) 的 B1 设计稿和后续实现记录。文中的代码行号、版本计划和待定事项反映各节写作时的情况。新增的 Next 设计决策另文记录。查找当前实现可从[模拟器管理模块](../../internal/emu/README.md)和[根包文件索引](../../internal/emu/ROOT_FILES.md)进入。

本文是 ModAVD/ModAVD#576 的 B1 设计稿，后面的 B2–B12 都照它做。范围是管理器（ModAVDManager）这一侧：怎么把「现在是哪种引擎」从宿主平台表里拆出来，变成实例自己的属性，同时保证经典引擎一个字节都不变。

文中的路径都相对仓库根目录，代码引用写成 `文件:行号`。`<root>` 是 ModAVD 根目录，`<sdk>` 是实际使用的 SDK（`sdkRoot` 设了就是它，否则 `<root>\sdk`）。

## 0. 摘要

1. 引擎类型是**实例属性**，记在 `mas-avd.json` 的 `instances.<i>.engine`；没有这个键就是经典引擎。
2. `root.Platform` 收缩成**宿主属性**（adb 名、包后缀、镜像 OS/架构、Windows/macOS 判定）。可执行文件名、qemu 名、镜像目录、目标 API、客体 ABI 这些「其实是引擎的」字段挪到新的 `engine.Spec`。
3. 经典引擎的启动参数、`config.ini`、`mas_<i>.ini`、`mas-avd.json` 写入保持逐字节不变。做法是**分派器调用原来的函数**，不重写经典分支；再用金样测试锁住。
4. 新引擎在 Windows 上直接开放，使用 Google Play 正式版镜像和随包的 KernelSU，支持复制、数据盘信息、整理、回收、下载盘、预读和扩盘。执行桥仅在整包提供匹配的两件库且逐实例启用后生效。0.51 预览版的 Google APIs 实例不能开机。
5. 两套引擎都在整包里，新引擎放在 `sdk\emulator\engine-next\`（已定；组包时上机核一次能不能从那里起，不行就改兄弟目录）。
6. 截图**已定**：在新引擎里实现和经典同名、同格式的共享内存（ModAVD/ModAVD#576 的 A8），随包的截图库不改。所以新引擎的 `Screenshot` 也是 `shm`，管理器这边读共享内存的调用点不用按引擎分。A8 做完之前，新类型的截图就是暂时不可用，不另做 adb 的退路。

### 下一版：新引擎执行桥

本节适用于已合入 [管理器 #478](https://github.com/ModAVD/ModAVDManager/pull/478) 并选择带 [整包 #640](https://github.com/ModAVD/ModAVD/pull/640) 双库的下一版候选。随包提供文件并不会自动启用任何实例。

- 普通模块和带执行桥模块共用版本 v10；带桥形态另核双库和钩子的内容摘要，不另起一套版本号。缺少任一应有的库或校验失败时提示「新引擎执行桥文件缺失或校验失败，请检查整包」；未选择随包携带时则不提供桥。不用经典实现补缺。
- 只有逐实例启用才随冷启动下发兼容名单；自动名单只含明日方舟官服（`com.hypergryph.arknights`），另外两份自动名单为空。未启用的实例不下发任何名单，显式空值不变。不新增开机后通过 ADB 补装的步骤。
- 已启用的实例冷启动回原厂时，只有核实是已完成的同一次开机、活模块的双库匹配且存在 `.bridge-starting` 守卫，普通开机才自动标记待恢复。没有守卫的偶发失败仍可在下一次冷启动重试。正常菜单是「停用执行桥」；待恢复时主按钮是「恢复并开机」，回到原厂入口，不删应用数据。
- 同一候选包的 B4 回归：记录明日方舟官服走执行桥并进入主界面；另外确认重返未来：1999 的 Play x86_64 版本可进入主界面，它是原生回归对照，不验证 ARM 转译。未上机不算通过。

## 1. 现状：宿主表里混进了引擎

`root.Platform`（`internal/root/platform.go:24-38`）现在同时装两类东西：

- **宿主的**：`ADB`、`PackageSuffix`、`MirrorOS`、`MirrorArch`。它们只跟这台电脑有关。
- **引擎的**：`Emulator`、`QEMU`、`QEMUHeadless`、`QemuDir`、`GuestABI`、`GuestArch`、`TargetAPI`、`SystemImageDir`、`SystemImageName`。它们跟「用哪套引擎、哪个系统镜像」有关。

`CurrentPlatform()` 每条平台行把这两类混在一起（`internal/root/platform.go:60-86`），全仓库有 118 处调用（`rg -n 'CurrentPlatform\(\)' --glob '*.go'`），典型漏点：

- 启动器路径：`internal/root/root.go:339-348`。
- 自编版判定：`internal/root/root.go:1013-1015`（扫 `qemu-system-x86_64-headless.exe`）。
- 建实例：`internal/avd/avd.go:763-788`（`target`、`image.sysdir.1`、`abi.type`）。
- 启动参数：`internal/emu/launch.go:62-111`。
- 进程认领：`internal/emu/manager.go:173-177`、`internal/adb/identity.go:45-66`。
- 窗口：`internal/emu/window.go:15-31`、`internal/win/window.go:61-102`。
- 更新：`internal/update/pkg.go:615-658`。
- 问题包：`internal/report/collect.go:637-638`。

`Platform.Windows()` 还借 `QemuDir == "windows-x86_64"` 判断宿主（`internal/root/platform.go:47`）。把 `QemuDir` 挪走时这一条必须先改成只看 `MirrorOS`，否则 macOS 行会被误判。

## 2. 引擎描述

### 2.1 元数据

- 键：`instances.<i>.engine`，字符串。常量放 `root.InstanceEngineKey`（`engine` 包引用它，`root` 不反向依赖 `engine`）。
- 取值：
  - 键不存在，或值为 `"classic"`：经典引擎。
  - `"next"`：新引擎（已定，见 §7.1；读的时候接受别名）。
  - 其它值：未知引擎。未知引擎**不允许开机、新建、改设置、碰磁盘**；`list` / `info` / `delete` 仍可用，并在结果里报出来。
- 只在非经典实例上写这个键。经典实例的 `mas-avd.json` 一个字节都不加，`"classic"` 也不写。
- `root.instanceKeyOrder`（`internal/root/root.go:634-635`）加上 `"engine"`，保证新键在文件里的位置固定。已有文件没有这个键，写入顺序不变。

`config.ini` 的引擎专属键：

| 键 | 经典 | 新引擎 |
| --- | --- | --- |
| `target` | `android-34`（macOS `android-35`） | `android-37.0` |
| `image.sysdir.1` | `system-images\android-34\google_apis\x86_64\` | `system-images\android-37.0\google_apis_playstore\x86_64\` |
| `trampoline.force_version` | 不写 | `10` |
| `hw.ramSize` | `<n>M` | 纯数字 `<n>` |

`trampoline.force_version` 只在新建时写（§7.14 已定）；开机前不再核对、不补写。

### 2.2 `engine.Spec` 草稿

放在新包 `internal/engine`（`engine.go`）。它只依赖标准库、`root` 和 `jsonord`；`root` 不依赖它，避免环。

```go
package engine

import (
    "modavd/internal/jsonord"
    "modavd/internal/root"
)

// Kind 是 instances.<i>.engine（root.InstanceEngineKey）。零值（""）按经典引擎处理：
// 这个键出现之前建的实例都没有它。
type Kind string

const (
    Classic Kind = "classic" // 键不存在也是它
    Next    Kind = "next"    // 新引擎（§7.1 已定；读时接受别名）
)

// Of 读一个实例的引擎类型。键不存在或 "classic" -> Classic；"next" -> Next；
// 其它值 -> ok=false（未知引擎，不许开机）。
func Of(meta *jsonord.Obj) (Kind, bool)

// Spec 是两种引擎之间不同的部分。宿主属性（adb 名、包后缀、镜像 OS/架构）
// 仍留在 root.Platform。
type Spec struct {
    Kind Kind
    Name string // 给人看："经典引擎" / "新引擎"

    // 可执行文件，都在 <sdk>\emulator\<Dir> 下。
    Dir          string // "" = <sdk>\emulator；新引擎 "engine-next"（§7.2 已定）
    Launcher     string // emulator.exe
    Qemu         string // qemu-system-x86_64.exe
    QemuDir      string // 经典 "windows-x86_64"；新引擎 "bin"（qemu 主程序在 bin\ 下，不和启动器并排）
    QemuHeadless string // 只有经典有：qemu-system-x86_64-headless.exe

    // 客体镜像。
    TargetAPI   string // "android-34" / "android-37.0"
    ImageSysdir string // image.sysdir.1，带末尾分隔符
    ImageName   string
    GuestABI    string
    GuestArch   string

    // 实例文件。
    DataDisk   []string          // 经典：userdata-qemu.img、userdata-qemu.img.qcow2；新引擎由引擎自己建（§7.4）
    RunLockDir string            // 经典：hardware-qemu.ini.lock；新引擎不用（只认运行时文件，§7.5）
    ConfigKeys map[string]string // 新引擎：trampoline.force_version=10（只在新建时写，§7.14）

    // 进程环境（相对 <root> 的目录；空 = 继承用户环境）。
    LocalAppDataRel string // 新引擎：runtime\next\localappdata（待定）
    AndroidTmpRel   string // 新引擎：runtime\next\tmp（待定）

    // 选项。
    MemoryChoices   []int
    DefaultMemoryMB int
    LowRAMBelow     int // 新引擎 4096；经典 0（永远不加 -lowram）

    // 能力。
    Window     WindowMode
    Screenshot ScreenshotMode
    Disk       DiskOps
    Features   Features
}

type WindowMode string

const (
    WindowEmulator WindowMode = "emulator" // 经典：qemu 自己带窗口
    WindowManager  WindowMode = "manager"  // 新引擎：管理器起自己的窗口程序
)

type ScreenshotMode string

const (
    // 两套引擎都是共享内存（§7.6 已定）：新引擎在引擎里实现和经典同名、同格式的
    // SHM_videmulator<console>，管理器不分引擎。
    ScreenshotSharedMemory ScreenshotMode = "shm"
)

type DiskOps struct{ Info, Compact, Trim, DownloadDisk, Grow bool }

type Features struct {
    Bridge, PlayStore, KernelSU bool
    GuestLibPatches             bool
    PreviewOnly                 bool // 入口由预览开关挡着（这一版没有引擎用它）
}

// For 返回这台电脑上 kind 的描述。ok=false 表示宿主跑不了它
// （新引擎第一版只有 Windows）。
func For(k Kind) (Spec, bool)
```

`LocalAppDataRel` / `AndroidTmpRel` 由 `adb` 包拼成发现目录和子进程环境，`engine` 不依赖 `adb`。

任务单要求的字段都能在上面找到：可执行文件 `Launcher` / `Qemu`，qemu 名 `Qemu`，所在目录 `Dir` / `QemuDir`，目标 API `TargetAPI`，镜像目录 `ImageSysdir`，数据盘文件名 `DataDisk`；启动参数和进程认领是 §2.3 的 `LaunchArgs` / `ClaimProcess`；窗口方式 `Window`，截图方式 `Screenshot`，磁盘操作 `Disk`。

### 2.3 `emu.engineOps` 草稿

启动参数、进程认领这些行为要用 `avd`、`host`、`emu` 自己的类型，不能放进 `engine`（会成环）。它们在 `internal/emu/engine.go` 里按引擎分派：

```go
// engineOps 是一套引擎在 emu 这一侧的行为。
type engineOps interface {
    Spec() engine.Spec
    LaunchArgs(avdName string, console, memoryMB int, o launchOptions, qemuExtra ...string) []string
    ClaimProcess(r *root.Root, p host.Process, i int) bool
}

// opsFor 按实例的引擎类型取行为；经典实现只调用现有的函数。
func opsFor(k engine.Kind) engineOps
```

`classicOps` 的 `LaunchArgs` 直接 `return buildLaunchArgs(...)`，`ClaimProcess` 直接 `return adb.QemuBelongsTo(...)`。这样经典路径的代码没有搬家，B4/B5 的改动只是加一层 switch。

### 2.4 两种引擎对照

| 项 | 经典引擎 | 新引擎 |
| --- | --- | --- |
| 元数据 | 无 `engine` 键 | `"engine": "next"` |
| 启动器 | `<sdk>\emulator\emulator.exe` | `<sdk>\emulator\engine-next\emulator.exe` |
| qemu | `qemu\windows-x86_64\qemu-system-x86_64.exe` | `bin\qemu-system-x86_64.exe`（在引擎目录的 `bin\` 下，**不和启动器并排**），**没有 `-headless` 版** |
| 进程树 | `emulator.exe` → `qemu-system-x86_64[-headless].exe` | `emulator.exe` → `qemu-system-x86_64.exe` + `crashpad_handler` |
| 目标 API | `android-34`（macOS `android-35`） | `android-37.0` |
| 镜像 | `system-images\android-34\google_apis\x86_64` | `system-images\android-37.0\google_apis_playstore\x86_64` |
| 运行锁 | `hardware-qemu.ini.lock` | 不用；只认运行时文件（§7.5） |
| 窗口 | qemu 自己的窗口 | 引擎永远 `-no-window`；管理器起 `fishtank.exe @<avd 名> -fishtank <控制台端口> -adb-server-port <这个根的 adb server 端口> -verbose`（`fishtank.exe` 在 `<sdk>\emulator\`，和经典引擎共用 Qt 库，§7.7） |
| 截图 | `SHM_videmulator<console>` 共享内存 | 同一个共享内存（引擎里实现，§7.6） |
| 发现目录 | 用户 `%LOCALAPPDATA%\Temp\avd\running` | 按根的专用 `LOCALAPPDATA`；`ANDROID_TMP` 指向当前用户拥有的专用目录 |
| 内存 | 默认 6144；3072/4096/5120/6144/8192 | 默认 6144；1024–8192；预设 1024/1536/2048/3072/4096/6144/8192；低于 4096 时 `-memory N -lowram` |
| 磁盘工具 | 全部 | 信息、关机整理、手动与自动回收、数据盘及启动预读（§7.10） |
| 执行桥 / Play 商店 / KernelSU | 支持 | 镜像自带 Play 商店，随包提供 KernelSU。可选模块执行桥与经典执行桥分开授权 |
| 客体库补丁 | 按 API 34 x86_64 镜像 | 按 API 37 x86_64 镜像，新补丁在 zygote 之前挂（ModAVD/ModAVD#580） |

### 2.5 `Platform` 里留什么

| 字段 | 去哪 | 理由 |
| --- | --- | --- |
| `ADB` | 留 | 宿主的 adb 文件名 |
| `PackageSuffix` | 留 | 发布包标识 |
| `MirrorOS` / `MirrorArch` | 留 | 宿主/镜像站 |
| `Emulator` | 挪到 `Spec.Launcher` | 引擎的 |
| `QEMU` / `QEMUHeadless` / `QemuDir` | 挪到 `Spec` | 引擎的 |
| `GuestABI` / `GuestArch` | 挪到 `Spec` | 镜像的 |
| `TargetAPI` | 挪到 `Spec` | 镜像的 |
| `SystemImageDir` / `SystemImageName` | 挪到 `Spec` | 镜像的 |

`Platform.Windows()` 改成 `MirrorOS == "win"`，`Supported()` 改成 `ADB != ""` 或显式 `HostSupported`。`CLI()` 不变。

迁移期间可以保留旧的访问器（`Root.EmulatorExe()` 等）作为经典兼容层，注释写明「classic only」，最后一个 PR 删掉。这样每个 PR 都能单独编译、单独回退。

### 2.6 目录和文件名

- 引擎目录：`sdk\emulator\engine-next\`（§7.2 已定）。放在现有 `sdk\emulator` 更新单元里面，`update` 的原子换目录和进程占用扫描都能直接覆盖它。组包时上机核一次引擎能不能从这个位置起；不行就改成兄弟目录 `sdk\emulator-next\`，那要同时改更新清单、单元列表和进程扫描前缀。
- 每根专用环境：`<root>\runtime\next\localappdata`、`<root>\runtime\next\tmp`（名字待定）。启动器、qemu、`crashpad_handler`、`fishtank.exe` 必须拿到同一套。
- 窗口程序 PID 记录：`<root>\avd\.mas_<i>.window`（JSON：PID、创建时间、引擎类型）。只按 PID + 创建时间收；它只用于窗口操作，不参与 qemu 认领（§7.5 只认运行时文件）。
- 数据盘文件名：经典是 `userdata-qemu.img` / `userdata-qemu.img.qcow2`（`internal/emu/disk.go:33-36`）。新引擎的数据盘由引擎第一次开机自己建：稀疏的 `userdata.img` 加一层 qcow2，数据实际写在 qcow2 里（§7.4）；管理器不建，只在配置里写大小，建完核对声明大小和稀疏属性。

### 2.7 新引擎的自编标记和版本（B3 新定，待维护者确认）

经典引擎的判据是在 headless qemu 里找 `free-page-reporting`（`root.SelfBuiltMark`）。新引擎没有 headless 版，这个判据不能沿用。新判据：

- 构建脚本在新引擎目录 `sdk\emulator\engine-next\` 里生成 `modavd-engine.json`，字段最小如下：

  ```json
  {
    "version": "0.50.1",
    "base_commit": "0123456789abcdef0123456789abcdef01234567",
    "sha256": {
      "emulator.exe": "<小写十六进制 SHA-256>",
      "bin/qemu-system-x86_64.exe": "<小写十六进制 SHA-256>"
    }
  }
  ```

- 管理器读这个文件，逐个核对其中记录的 SHA-256 和目录里的实际文件。`sha256` 的键是相对标记文件所在目录的路径，用 `/` 分隔：每一段非空，不是 `.` 或 `..`，不以 `/` 开头，不带反斜杠、盘符或冒号；不合规的键算 `invalid`。启动器 `emulator.exe` 和 qemu 主程序 `bin/qemu-system-x86_64.exe`（qemu 的相对路径就是 §2.4 规格里的 `QemuDir` + `Qemu`）两项都必须有，缺一项算 `invalid`。只记了启动器的旧写法也 `invalid`（还没发过版，不兼容）。
- 文件不在、解析不了（不是 JSON、没有 `version`、没有 `sha256`、缺必有的项、名字或哈希格式不对），都算「不是自编版」，分别是 `missing` / `invalid`。记了的文件不在、或者哈希对不上，算 `mismatch`。只有标记文件本身不在才是 `missing`。
- 新引擎的版本信息仍读它自己目录里的 `source.properties`（`Pkg.Revision`、`Pkg.BuildId`）；给人看的 ModAVD 版本取自标记文件的 `version`，标记不可用时退回 `Pkg.BuildId`。
- 更新包校验（`update.checkEmulator`）在包里带 `engine-next` 时同样核对它的启动器、qemu 和标记文件。

## 3. 调用点清单

搜法：`CurrentPlatform\(\)`、`TargetAPI|SystemImageDir|SystemImageName|QEMUHeadless|\.QEMU\b|\.Emulator\b|QemuDir`、`EmulatorExe\(\)|QemuHeadlessExe\(\)`、`hardware-qemu|bootcompleted\.ini`、`SHM_videmulator|screencap`、`userdata-qemu`、`MemoryChoicesMB|DefaultMemoryMB`。下表是结果里要改的、要特别确认的，以及确认不动的。

「任务」列写两个时，第一个是这一行归属的 PR，第二个是同一个改动必须顾到的相邻能力（例如 B5 的进程识别和 B6 的窗口目标）。

### 3.1 `internal/root/`

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/root/platform.go:24-38` | `Platform` | 宿主和引擎字段混在一起 | 只留宿主字段，其余进 `engine.Spec` | B2 |
| `internal/root/platform.go:43` | `Supported` | `Emulator != ""` | 宿主判定（`ADB != ""`） | B2 |
| `internal/root/platform.go:47` | `Windows` | `QemuDir == "windows-x86_64" && MirrorOS == "win"` | `MirrorOS == "win"`（先改这条，macOS 行才安全） | B2 |
| `internal/root/platform.go:8-20` | `platformKeyFiles` | 用 `Platform.Emulator/QEMU/QemuDir` | `engine.Spec.PackageFiles()`，按引擎 | B3 |
| `internal/root/platform.go:60-86` | `CurrentPlatform` | 三行平台表带引擎字段 | 三行只填宿主字段；经典引擎值进 classic spec | B2 |
| `internal/root/root.go:339-341` | `EmulatorExe` | 拼 `Platform.Emulator` | 按实例引擎拼 `Spec.Launcher`；经典结果不变 | B2 |
| `internal/root/root.go:345-348` | `QemuHeadlessExe` | 拼 `QemuDir/QEMUHeadless` | 经典专用；新引擎没有 headless 版 | B3 |
| `internal/root/root.go:217-232` | 布局常量 | `SystemImageDir` 写死 android-34 | 经典常量保留（AUTO-MAS 兼容），新值进 spec | B2 |
| `internal/root/root.go:634-635` | `instanceKeyOrder` | 没有 `engine` | 加 `root.InstanceEngineKey` | B2 |
| `internal/root/root.go:896-898` | `keyFiles` | 包级一次算好 | 按引擎取 | B3 |
| `internal/root/root.go:929-969` | `Components` | 模拟器行和系统镜像行按经典 | 按引擎（默认经典，新引擎按需） | B3 |
| `internal/root/root.go:972-1000` | `Missing` / `MissingError` | 不分引擎 | `MissingFor(kind)`，默认经典 | B3 |
| `internal/root/root.go:1002-1015` | `EmulatorPresent` / `EmulatorSelfBuilt` | 经典 key files + headless qemu 里的标记 | 按引擎的 key files + 自编版判据 | B3 |
| `internal/root/root.go:1072-1083` | `emulatorProps` / `EmulatorBuild` / `EmulatorVersion` | 读经典 `source.properties` | 按引擎目录读 | B3 |
| `internal/root/components.go:74-101` | `WindowsComponents` | 系统镜像行写死 android-34 | 经典行保持；新引擎镜像单独一行，按需 | B3 |
| `internal/root/components.go:153-167` | `SDKComponents` | 这台电脑的组件表 | 默认经典；加 `EngineComponents(kind)` | B3 |
| `internal/root/components.go:172-209` | `DarwinComponents` | macOS 的官方包 | **不动**，仍是经典行 | B3 |
| `internal/root/emubuild.go` | 构建号解析 | 与引擎无关 | 不动 | — |

### 3.2 `internal/avd/`

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/avd/avd.go:28` | `MemoryChoicesMB` | 一套 3072…8192 | 按引擎（新引擎 1024–8192；预设 1024/1536/2048/3072/4096/6144/8192） | B2 |
| `internal/avd/avd.go:49` | `DefaultMemoryMB` | 6144 | 按引擎（两套都是 6144） | B2 |
| `internal/avd/avd.go:77-80` | `TargetAPI` / `SystemImageSysdir` | android-34 | 进 `engine.Spec`；经典常量保留到迁移完 | B2 |
| `internal/avd/avd.go:88-126` | `ConfigTemplate` | 模板里 `target=android-34` | 经典模板不动；新引擎在模板之后覆盖自己的键 | B2 |
| `internal/avd/avd.go:270-276` | `Instance` | 只有 config.ini 的内容 | 加 `Engine engine.Kind` | B2 |
| `internal/avd/avd.go:451-487` | `List` | 不读 mas-avd.json | 读一次元数据，填每个实例的 `Engine`（失败按经典/未知处理，不挡住列实例） | B2 |
| `internal/avd/avd.go:553-564` | `MemoryFor` / `memoryForMeta` | 一套选项 | 按引擎的选项和默认值 | B2 |
| `internal/avd/avd.go:575-597` | `ValidateOptions` | 一套选项 | 按引擎；数据盘策略也按引擎 | B2 |
| `internal/avd/avd.go:715-856` | `Create` | `CurrentPlatform()` 的 target/镜像；元数据不写 engine | `CreateOptions.Engine`；按引擎写 target/镜像/`trampoline.force_version`（只新建时，§7.14）/`hw.ramSize`；非经典才写 `engine` 键；新引擎只写数据盘大小，盘由引擎第一次开机建（§7.4） | B2 |
| `internal/avd/avd.go:866-930` | `RegisterCopy` | target 空时用 `CurrentPlatform().TargetAPI` | target 空时用实例引擎的 spec；保留复制来的 `engine` 键 | B2 |
| `internal/avd/avd.go:984-1170` | `Update` | 内存一套选项；`data-gb` 不分引擎 | 内存按引擎；新引擎按能力和镜像检查 `data-gb`/磁盘模式 | B2/E12 |
| `internal/avd/avd.go:1238-1278` | `Delete` | 删实例目录 | 同时按 `Spec.DataDisk` 清理（若新引擎有目录外的盘） | B2/B10 |

### 3.3 `internal/emu/`：启动和开机

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/emu/launch.go:62-111` | `buildLaunchArgs` | 一套经典参数 | 分派器：经典分支原样调用现有函数；新引擎分支在新文件里 | B4 |
| `internal/emu/launch.go:145-178` | `prepareLaunch` | 组件检查不分引擎；扩盘/预取总是做 | `MissingFor(inst.Engine)`；磁盘步骤按能力 | B4/B10 |
| `internal/emu/launch.go:183-283` | `launchPlanFor` | `-memory`、声音、窗口、`-save-path`、环境 | 按引擎；新引擎低于 4096 时加 `-lowram`；新引擎永远无引擎窗口；`hw.ramSize` 纯数字 | B4 |
| `internal/emu/launch.go:274` | `settings.EmulatorEnv` | 宿主 Windows 判定 | 宿主判定保留；新引擎另外加按根环境 | B4 |
| `internal/emu/launch.go:369-421` | `startEmulator` | 起 `Root.EmulatorExe()`；经典进程记录 | 按引擎起启动器；新引擎记录启动器 PID 和它下面的 qemu | B4/B5 |
| `internal/emu/launch.go:380-401` | 窗口/键盘映射判断 | `Windows() && !-no-window` | 新引擎永远无引擎窗口：键盘映射挂到窗口程序那次判断上 | B4/B6 |
| `internal/emu/launch.go:418` | 启动失败消息 | `Platform.Emulator` | 实例引擎的启动器名 | B4 |
| `internal/emu/launch.go:436-450` | `emulatorEnv` | 私有 adb 环境 + GPU/主题 | 新引擎再加 `LOCALAPPDATA`、`ANDROID_TMP`；经典一项不加 | B4 |
| `internal/emu/launch.go:452-476` | `keymapLaunchEnv` | 按 qemu 进程判断 | 新引擎按窗口程序 PID 判断 | B6 |
| `internal/emu/start.go:470` | `startFindQemu` | 经典扫描 | 引擎认领 | B5 |
| `internal/emu/start.go:489-530` | 运行中接管 | 用 `qemuWindowed` 判断窗口/无头 | 按引擎：新引擎的「带窗口」= 窗口程序在跑 | B5/B6 |
| `internal/emu/start.go:560-620` | 启动一轮 | 起模拟器；setup marker 先记父进程 emulator.exe | 按引擎；新引擎记启动器再换成 qemu | B5 |
| `internal/emu/start.go:907-1027` | `waitBoot` | `bootcompleted.ini` + getprop | 按引擎的开机信号；新引擎不依赖经典文件 | B5 |
| `internal/emu/start.go:1054-1060` | `emulatorReportedBoot` | 读 `bootcompleted.ini` | 经典保留；新引擎用引擎自己的信号（待定） | B5 |
| `internal/emu/start.go:1089-1132` | `watchBootProcess` / `qemuAfterSetup` | 按 qemu 身份 | 按引擎的进程身份（可能含窗口程序） | B5 |
| `internal/emu/start.go:1157-1182` | `guestShuttingDown` / `waitShutdown` | 等 qemu 退出 | 新引擎同时看控制台回复和进程退出 | B5 |

### 3.3b `internal/emu/`：检查、开机后设置、首次开机

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/emu/check.go:275-293` | `emulatorFacts` | 读经典启动器和 headless qemu | 按引擎的启动器、自编标记 | B3 |
| `internal/emu/check.go:298-310` | `platformEmulatorItem` | macOS 特例 + 经典 | 经典分支不变；新引擎按自己的 spec | B3 |
| `internal/emu/check.go:312-348` | `emulatorItem` | 经典版本/构建号 | 按引擎（版本来自各自 `source.properties`） | B3 |
| `internal/emu/check.go:412-420` | `accelerationItem` | `Root.EmulatorExe()` | 按实例引擎的启动器 | B3 |
| `internal/emu/check.go:99-122` | `precheckBeforeLaunch` | 开机前的第二道组件检查读默认经典的 `Components()` | 按实例引擎取组件和 `MissingFor(inst.Engine)`，和 `prepareLaunch` 用同一个引擎；验收用「只有 API 37、没有 API 34 的根」 | B3/B4 |
| `internal/emu/check.go:443-488` | `checkAcceleration` | 在经典目录跑 `-accel-check` | 按引擎目录跑，缓存键带引擎 | B3 |
| `internal/emu/check_darwin.go:20-50` | macOS 镜像检查 | 经典 android-35 | **不动** | B3 |
| `internal/emu/afterboot.go:181-221` | `tune` / `shot` / `diskLog` | 宿主判断 + 经典共享内存截图 | 宿主判断保留；截图都是共享内存（§7.6，新引擎等 A8）；磁盘步骤按能力 | B5/B10 |
| `internal/emu/afterboot.go:558` | `tuneHostScheduling` | 宿主 Windows | 不动（宿主） | — |
| `internal/emu/afterboot.go:826-840` | `setupBalloon` | macOS 特例 + 经典 virtio-balloon | 按引擎：新引擎的设备名/属性不同 | B4 |
| `internal/emu/firstboot.go:28-50` | `debloatPackages` | API 34 的预装包名 | 按引擎/API 的包表；新引擎另有一份 | B2 |
| `internal/emu/firstboot.go:55-97` | `firstBootInit` | 桌面、渲染器、蓝牙等 | 按引擎：新引擎不支持的步骤跳过并记录 | B2 |
| `internal/emu/firstboot.go:112-129` | `writeInitMeta` | 写 launcher/renderer | 不变（字段是通用的） | — |

### 3.3c 新引擎首个版本做哪些开机后步骤（B5 已定）

新引擎的 `afterBoot` 先调用 `afterBootNext`（`internal/emu/afterboot_next.go`），完成初始化或后续检查、宿主输入法设置。成功返回、启动未取消且无需重启时，最后一批步骤分四路同时做（`internal/emu/afterboot_lanes.go`），全部做完才返回。有 root 时，其中一路先调用 `setupLaunchPrefetch`，再按需调用 `autoTrim`。自动回收失败只写日志，保留原开机结果。

| 步骤（函数） | 新类型 | 理由 |
| --- | --- | --- |
| 等安卓开机完成（`waitBoot`，`sys.boot_completed`） | 做 | 和经典同一个开机信号（任务单的上机事实）。 |
| 关蓝牙（`svc bluetooth disable`） | 做 | 不关的话蓝牙进程会一直占满一个核（上机事实）。 |
| 关 UWB（`cmd uwb disable-uwb`） | Windows 新引擎 Google Play，无需 root | 仅在管理器新启动 QEMU 时设置。安卓保存设置后，下次冷启动不再查找硬件服务。冷启动时先读到 `settings_toggle=false` 才记 `uwbDisabled`，以后保留用户选择。若过早关机导致设置丢失，下次冷启动会重试。 |
| 首次初始化记录（`initialized` / `initializedAt` / `initErrors`） | 做 | 新建流程据此判定初始化完成；做完就关机。 |
| 关机：`sync` → 控制台 `kill` → 等进程退出 | 做 | 先 sync 再退出。控制台回 `KO: Deadline Exceeded` 但进程正常退出也算成功；只有进程退出才算。等不到时沿用经典的超时和强制结束。 |
| 开机守护（`startBootWatch`） | 遮罩恢复、智能内存、宿主占用记录 | Windows 上每次开机都随 QEMU 起 `__bootwatch <root> <i> <pid> <created> --overlay-only`，无头也起：按本次 QEMU 身份恢复残留窗口，每分钟记电脑的内存和 CPU 前几名，并做宿主采样（和经典引擎同一套记录）。不跑客体重启后的补设置和 ADB 维护。 |
| 客体库补丁 | 不做经典的开机后补丁和写盘；Play 模块在 zygote 前挂载 Vulkan HAL 补丁副本，Google 转译库保持原版。linker64 仍由 `EnsureLinkerAlias` 兜底。 | `PlayLibraries` 只用于 API 37 Play x86_64。管理器从共享只读镜像按哈希制作副本；每次冷启动脚本核对原库和副本，不覆盖已有挂载。模块升级下次开机生效，不为换库杀应用。 |
| 执行桥（`setupBridgeGames`、`setupNoSigsegv`、桥的安装/更新） | 独立实现 | `ModuleBridge` 仅供新引擎使用。关机后运行 `modavd bridge <i> install` 或 `uninstall`，管理器可恢复原厂入口。名单随冷启动传送，不运行经典安装脚本。 |
| Play 商店、KernelSU | 镜像自带商店，默认启用 KernelSU | `ensureNextKernelSU` 检查并安装模块。需要冷重启时先返回，重启后继续设置。Windows 上新建数据不加密的实例时不重启（`createGoesOn`）：模块、Digitalis 和 InstallerX 只暂存，同一次开机接着做首次设置，用户第一次开机时生效；这次开机跳过机型和名称核对、linker64 别名和开机服务回执，也不启动会断开重连网络的联网检测兜底。写死 Digitalis、开了按应用代理、有组件没暂存上、要撤回应用 root 或 `su` 不可用时仍重启一次；重启后模块还没生效，新建照旧报错。 |
| 桌面（`installLauncher`、`ensureListLauncher`、卸载 Pixel 桌面、`showListHome`） | 做 | API 37 镜像的桌面就是 Pixel Launcher，包名和 API 34 相同（上机读到），装列表桌面、设默认、卸 Pixel 的命令照经典；预装应用表只停用镜像里确实有的包。 |
| 宿主输入法（`setupNextHostIme`） | 做 | 必要设置之后检查，也用于接管已启动实例。 |
| 语言/时区（`applyRegional`、`applyZoneOnce`） | 做 | 语言经 `updatePersistentConfiguration` 写入，时区在启动时经 `-timezone` 设一次；API 37 上 `persist.sys.locale` 为空、语言在 `ro.product.locale`（上机事实），读语言已有这个回退。 |
| 通知音（`setupNotificationSound`） | 不做 | 没在新引擎上验证。 |
| 流量提醒和上限（`SetupNextDataAlerts`） | Windows 上的 Google Play + KernelSU | Android 17 的 user 镜像不允许用经典的 `cmd phone cc`。通过系统网络策略服务，只把系统推断的移动数据策略改成显式关闭提醒和上限，保留用户设置。读回确认后记 `dataAlertsQuiet`，失败下次开机重试。 |
| 按应用代理 | Google Play + KernelSU，冷启动生效 | 按实例镜像 ABI 选 `modavd-proxyd`，模块在 `boot-completed.sh` 启动，设置及状态在模块私有目录。 |
| 直通链、Vulkan 模式（`setDirectChain`、`reportDirectChain`、`setupVulkanMode`） | 不做（等上机验证） | 经典调优，依赖客体里的东西。 |
| 资源监视（`setupResWatch`） | 做 | E26：和下载盘同一条路（客体脚本、`su 0`），排在下载盘之后。脚本只读 /data/media 和 FUSE 视图，用的是 AOSP 一直提供的路径和 toybox 命令；FUSE 视图、logcat 和 su 的权限还要上机看。 |
| 方向（`setupOrientation`） | 做 | `wm user-rotation` / `wm fixed-to-user-rotation` 在 API 37 上可用（上机读到 `free` / `default`），结果和经典一致；标题栏点旋转的回调不在这一轮。 |
| 应用保活 | Google Play + KernelSU，冷启动生效 | 维持新引擎原有默认行为（保活）。只有明确关闭保活后，模块才以 shell 身份启动后台清理脚本。 |
| 宿主 logcat 采集（`ensureLogcat`） | 做（普通开机即开，不依赖 KernelSU） | 沿用经典的独立采集进程、256 MiB 换行切分、每台最多保留 10 个已关闭的分段。普通实例共享 512 MiB 历史额度，adb 重新登记后自动恢复。 |
| 诊断模式 | Google Play + KernelSU，支持运行中切换 | 宿主调整已有 logd 的缓冲区、扩展到 kernel 与 dmesg 并使用 4 GiB / 30 天保留；关闭后切回上面的普通采集，不停掉采集。无模块载荷或冷启动要求。 |
| 时钟源（`recordNextClocksource`） | 做（只在 Windows 上） | 开机带 `tsc=nowatchdog`（`-append`，各种镜像都带），开机后记录时钟源，读到 `tsc-early` 时等一秒再读一次，仅在确认时钟源回退时警告。有 root 时读 sysfs、存 `dmesg`；没有 root 时 SELinux 可能不让读，改取模拟器日志里客体内核的输出（`-show-kernel`）。 |
| 宿主调度调优（`tuneNextHost`） | 做（只在 Windows 上；优先级和进程节流上机验证过，X3D 绑核没有） | 和经典同一套 `hostsched`：优先级、X3D 绑核、进程节流，对象是认领到的 `qemu-system-x86_64.exe`，不是启动程序；每次完成的开机都做，接管的也做。引擎自己开机时就关了进程节流（`System::DisableAppNap`），`qos_boost = false` 时交还给系统；优先级和绑核引擎不管。 |
| 空闲状态表、idlepoll（`sync_io`、`setupIdlepoll`） | 不做（先测） | `ioeventfd=off` 引擎自己总带（`VirtioIoeventfdConfig`）；空闲状态表和忙等循环在新引擎上的收益没测过，`sync_io` 标成只对经典引擎。 |
| 截图共享内存（`shot`） | 不做（等上机验证） | 新引擎的共享内存（A8，§7.6）还没做。 |
| 数据盘预读与启动预读（`startDataPrefetch`、`setupLaunchPrefetch`） | 做 | E11 支持宿主预读覆盖层和开机后在客体回放。 |
| 自动回收（`autoTrim`） | 按期触发 | 接管已运行实例、首次设置、新建过程中的各次开机、关闭 KernelSU 或等待模块重启时都跳过。Android 17 的回收效果待上机核对。 |
| 数据盘扩容（`checkDataSpace`） | 按能力 | Play 镜像取得 root 且无需重启后按实际挂载设备在线扩展 ext4，记录可用空间。 |
| 下载盘（`setupDownloadDisk`） | 做 | E10：客体脚本在 API 37 镜像上不用改，loop 盘、overlayfs、`su 0` 都能用（12-16 上机）。 |
| 持久设置（`setupPersistentSettings`） | 做 | 每次开机写一遍 `hide_error_dialogs`、`network_watchlist_enabled`，和经典一致；adb shell 就能写，不需要 root，已有的实例下次开机补上。 |
| 客体回写、气球、cpuinfo、未知应用安装（`setupGuestWriteback`、`setupBalloon`、`cpuinfo`、`allowInstallSourcesScript`） | 不做（等上机验证） | 经典调优，没在新引擎上验证。 |
| 网络（`setupNetwork`） | 独立实现（只在 Windows 上，Google Play + KernelSU） | 经典的 `mas-wifi-fastpath.sh` 要有虚拟 Wi-Fi 做门面，新引擎的 Wi-Fi 只有 netsim 一种后端，关着 netsim 就没有热点。改为多给一块网卡（`next_wifi`，PCI 插槽 `contract.NextWiFiSlot`），模块在 `post-fs-data.sh` 用镜像自带的 `virt_wifi` 包成 `wlan0`（`ksu/wifi.go`），开机后存一次网络（`SetupNextWiFi`；新建时还没有 `wlan0`，由 `SaveNextWiFi` 先存好）；安卓因联网检测不通停用它时重新存一次（ModAVD/ModAVD#897）。不改路由，流量直接走这块网卡；建不起来就照旧走 eth0 的移动数据。 |
| `/sdcard` 等待（`waitSDCard`） | 不做 | 初始化只需要 sync 和关机，不往 /sdcard 写东西。 |
| 关机前 HOME（`sendHome`）、下载中记录与内核日志（`recordBeforeShutdown`）、下载盘释放 | 不做 | 关机只要 sync 后退出；这些是经典关机流程的附带步骤。 |
| 不经 adb 的关机通道（`next_control`） | 做（只在 Windows 上，Google Play + KernelSU） | 客体一侧是 ramdisk 里的 `modavd-preinit`：在 init 之前启动，等策略加载后向 KernelSU 申请 `ksu` 域，占住名为 `org.modavd.control` 的 virtio-serial 端口。它不依赖 adbd、模块和 `/data`，所以旧实例第一次开机就有。宿主一侧是 QEMU 开的 AF_UNIX 套接字，放在根目录的 `runtime\next\ctl`，目录只留给当前用户；路径太长或那个盘不支持时放在 `%LOCALAPPDATA%\ModAVD\ctl`。不开 TCP 端口（客体能连到宿主的本机端口）。协议见 `internal/guestctl`。保存、关机先走它，不通再走 adb；system_server 不在时由 init 关机。adb 没有应答时，数据不加密的实例还用它判断状态：先看本轮引擎日志有没有报告开机完成，再问一次，回答里有没有在关机和本次开机的标识。通道一次只服务一个客户端，所以问到的结果保留 5 秒，偶尔没有应答时最多沿用 15 秒，一直没有应答就逐次拉长间隔；窗口已被关闭时不问，直接按正在关机显示。 |
| 自动信任这台电脑的 adb | 做（条件同上，并且 `/data` 不加密） | 管理器把当前用户 `adbkey.pub` 里的公钥放进 ramdisk 的 `modavd_adb_key`，它也算进缓存文件名的哈希。`modavd-preinit` 在 init 启动前读出来交给客体程序，后者等镜像自己的 `ranchu-adb-setup` 跑完、system_server 还没起来时追加到 `adb_keys`，不依赖控制端口。`ranchu-adb-setup` 只在没有 `adb_keys` 时写模拟器的公钥，所以要排在它后面。开机完成后把 `adb_allowed_connection_time` 设为 0，再核对一次：框架启动时会丢掉过期的公钥。 |
| 没开完机后照样用 Digitalis | 做（只在 Windows 上，Google Play + KernelSU，`next_control` 开着） | Digitalis 模块挂载前放一个「没开完机」的标记，开完机删掉；标记还在就留在 Google 转译。它分不清是 Digitalis 卡住了，还是用户关的机。所以由管理器判断：每次启动记下「这次要了 Digitalis」，核对过才清掉，据此数出连续几次没开完。不到三次、上一次又不是等到超时的，就在启动参数里带一个这次启动专用的 `modavd.digitalis_try=`。客体程序等 `/data` 正式挂好（init 随后设置 `ro.crypto.state`），抢在 KernelSU 跑模块脚本之前删掉标记，并把这个编号记在模块目录里：安卓自己重启时启动参数不变，同一个编号不会再删第二次，仍退回 Google。来不及或没有客体程序时，和以前一样这一次用 Google。规则在 `internal/emu/ksu/translator.go`。 |
| 开机后的脚本由客体启动 | 做（只在 Windows 上，Google Play + KernelSU，`next_control` 开着，`/data` 不加密，第一次开机除外） | 下载盘、资源监视、启动预读和联网检测的脚本嵌在 `modavd-preinit` 里（`internal/guest/scripts`），启动参数 `modavd.work=` 列出要做哪几项和要打开的应用。`sys.boot_completed` 之后，客体程序把脚本写到 `/data/local/tmp` 原来的位置再启动，权限和经 adb 时一样：前三个是 root，联网检测是 shell。预读程序在整包里，不进 ramdisk：客体里上次留下的那份和参数里的哈希对得上才启动，否则这一项仍由管理器经 adb 推送。管理器用 `WORK` 请求读一次结果，结果带内核的 boot_id；数据盘还可能要扩容时（刚改大、没有读数或上次没扩满），下载盘和资源监视不交给客体：下载盘要按扩容后的空间判断，空间不够会在几秒内放弃这次开机。联网检测先等 Wi-Fi 连上，最多 30 秒，否则只会看到移动数据；这段等待不计入管理器读的结果。客体程序不在、版本旧或没接的部分照旧走 adb，在而没答的只记日志，不会两边各起一次。接管已在运行的实例时，先等客体程序做完，再照旧经 adb 核对。 |
| 带窗口开机 | 不做 | 窗口程序是 B6；这次一律按无头开，调用方要窗口时在返回里说明。 |

**按应用代理、应用保活和诊断（E25）**。不改 `post-fs-data.sh` 的时序：需要包管理器、活动事件和 logd 的步骤在
`boot-completed.sh` 运行。启动参数只带设置摘要，没有服务器、DNS 或包名。模块只在摘要匹配时才运行本次服务，
所以关机后撤销设置、升级中暂存了旧副本或用原始底座启动，都不会重新启用旧配置。代理仅在开关打开且名单非空时打包。
代理和清理进程随客体关机退出，规则也不跨冷启动；不从 adb 启动它们。保活打开时没有清理进程，保活关闭时仍有 60 秒宽限。
普通开机即在宿主持续采集 logcat，adb 重新登记后恢复；诊断由宿主处理，不进模块摘要，也不写持久属性；关闭诊断只把本实例自己的采集切回普通缓冲区，不影响外部 logcat。

模块更新同时核对当前目录和 `modules_update` 中实际的脚本、程序、配置哈希，不用 `module.prop` 推断当前内容。
启动器自己拉起的实例在需要切换服务时复用一次冷重启；接管中的实例不重启。接管后如只在客体内重启，新的模块设置
仍不在这次启动参数授权范围内；不到完全冷启动，不运行摘要不匹配的旧代理或清理。
完成常规开机步骤后再核验代理与清理各自的本次 boot ID 回执，而不是把安装成功当作服务就绪。代理未就绪按启动失败；
后台清理和诊断失败只警告。损坏的代理字段只警告、按关闭处理。 代理回执要求按启动时的选择记录，绑定 QEMU 的 PID/创建时间和客体
boot ID，不随调优标记过期；对同一次启动重试仍检查，检查前不报就绪。新 QEMU 使用自己的选择；同一 QEMU
内 Android 重启仍用原启动参数，只接受新 boot ID 的回执，不倒推下次冷启动的设置。禁用 KernelSU 后不能开启这些功能，诊断不会显示为开启；
已设了有效代理的实例需先关闭代理或恢复 KernelSU，
避免启动后误以为名单内应用仍走代理。

### 3.4 `internal/emu/`：进程、状态、关机

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/emu/manager.go:143-146` | `shmName` | 控制台端口拼 `SHM_videmulator` | 两套引擎都填（§7.6） | B5 |
| `internal/emu/manager.go:150-171` | `cmdlineMatches` | `-avd` + `-ports` | 两套引擎都先按它筛；新引擎参数名待确认 | B5 |
| `internal/emu/manager.go:173-177` | `isQemuName` | 经典 qemu 名或 `qemu-system` 前缀 | 引擎 qemu 名列表；两套都包含 `qemu-system` | B5 |
| `internal/emu/manager.go:184-224` | `scanQemuOf` | 经典 qemu + `QemuBelongsTo` | 每根一次读引擎，按引擎认领；窗口程序按 PID 记录另认 | B5 |
| `internal/emu/status.go:40-47` | `closingItself` | adb 不通 + 没有未完成的开机 | 按引擎的证据（新引擎看窗口程序/进程树） | B5 |
| `internal/emu/status.go:71-101` | `StopTargets` | qemu 扫描 | 按引擎；新引擎含窗口程序 | B5 |
| `internal/emu/status.go:162-290` | `instanceInfo` | 经典 PID/窗口/截图字段 | 加 `Engine`；窗口和截图按引擎；新引擎 PID 说明是哪个进程 | B5/B6 |
| `internal/emu/status.go:172` | `Screencap.Shm` | 总是填共享内存名 | 只有共享内存截图才填 | B5 |
| `internal/emu/status.go:186` | `qemuWindowed` | 由 qemu 命令行判断 | 按引擎：新引擎窗口在窗口程序 | B6 |
| `internal/emu/status.go:201` | `ShmReady` | 查共享内存 | 只有共享内存截图才查 | B5 |
| `internal/emu/stop.go:146-265` | `Stop` | 关 qemu | 按引擎；新引擎先关窗口程序（等于安全关机）再等引擎 | B5/B6 |
| `internal/emu/stop.go:294-341` | `waitStartingQemu` | 经典 qemu 扫描 | 引擎认领 | B5 |
| `internal/emu/stop.go:511-571` | `runStop` | 优雅关机等 qemu 退出 | 新引擎要同时看控制台回复和进程退出 | B5 |
| `internal/emu/stop.go:604-634` | `endQemu` | 控制台 kill + terminate | 按引擎；新引擎的判定不同 | B5 |
| `internal/emu/stop.go:661-726` | `stopOpsFor` | 经典 adb 控制台、下载盘、`KillTree` | 引擎专属 ops；新引擎不碰下载盘 | B5/B10 |
| `internal/emu/stop.go:728-793` | `qemuKill` / `waitQemuExit` | 只等 qemu | 新引擎还要等窗口程序 | B5/B6 |
| `internal/emu/stop.go:266-292` | 停止记录 | 记 qemu PID/创建时间 | 记引擎类型和窗口程序 PID，供重启判断 | B5 |

### 3.5 `internal/emu/`：窗口、遮罩、磁盘、克隆、新建、导入

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/emu/window.go:15-31` | `qemuWindowed` / `windowedFrom` | 由 `-headless` 可执行文件和 `-no-window` 判断 | 按引擎；新引擎 qemu 永远无窗口，窗口程序才有窗口 | B6 |
| `internal/emu/window.go:35-46` | `windowConflict` | 运行中不能换窗口方式 | 按引擎；新引擎的「窗口」是窗口程序 | B6 |
| `internal/emu/window.go:58-94` | `SetWindowVisible` | 对 qemu 窗口 | 新引擎对窗口程序 PID | B6 |
| `internal/emu/bosskey.go:47-93` | `BossKeyTarget` / `BossKeyTargets` | 记 qemu PID 和 qemu 窗口 | 新引擎记窗口程序 PID；`arrange_windows.go:20-24` 跟着用 | B6 |
| `internal/emu/overlay_windows.go:34-38` | `winWindows` | qemu 窗口 | 按引擎的目标 PID 和窗口匹配 | B6 |
| `internal/emu/overlay_windows.go:43-74` | `RunBootOverlay` | 参数是 qemu PID | 新引擎传窗口程序 PID（或另起遮罩） | B6 |
| `internal/emu/disk.go:33-36` | 数据盘文件名 | 经典 | 进 `Spec.DataDisk` | B10 |
| `internal/emu/disk.go` | `DiskTrim` | 客体回收 | 按引擎检查 discard，再请求空闲维护 | E9 |
| `internal/emu/disk.go:281-362` | `DiskInfo` | 读 overlay + qemu-img | 先查能力再打开文件 | B10 |
| `internal/emu/disk.go` | `DiskCompact` | qemu-img 重写 | 按引擎选盘，新引擎再核对临时盘的后备链 | E8 |
| `internal/emu/datagrow.go:3-11` | `growData` | 按经典 ext4 数据盘 | 新引擎先核对可写的 ext4 挂载 | E12 |
| `internal/emu/autogrow.go:57-58` | `dataDiskFiles` | 经典盘名 | 进 spec；按能力自动扩盘 | E12 |
| `internal/emu/autogrow.go:117-171` | `applyAutoDisk` / `checkDataSpace` | 每次开机都做 | 按能力 | B10 |
| `internal/emu/autotrim.go:84` | Windows 判断 | 宿主判断 | 换成引擎能力判断 | B10 |
| `internal/emu/autotrim.go` | discard 探测 | 经典 `vdc` | 新引擎查 `/data` 挂载设备 | E9 |
| `internal/emu/dldisk.go:58` | `setupDownloadDisk` | 只看宿主 Windows | 再看引擎能力 | B10 |
| `internal/emu/prefetch.go` / `dataprefetch.go` | 数据盘预读 | 经典盘 | 按能力 | B10 |
| `internal/emu/clone.go:77-82` | `cloneSkipFiles` / `cloneMetaDrop` | 经典文件；可能丢键 | 保留 `engine` 键；按引擎跳过文件 | B2 |
| `internal/emu/clone.go` | `cloneBacking` | qemu-img 处理 | 只在同类型之间复制，保留新引擎密钥盘的后备链 | B2 |
| `internal/emu/crud.go:28-170` | `Create` | 经典选项 | 引擎请求；新引擎先补镜像；非法选项早拒 | B2 |
| `internal/emu/crud.go:286-398` | `Update` | 内存/数据盘 | 引擎不可改；关闭 KernelSU 时拒绝新引擎数据盘扩容 | B2/E12 |
| `internal/emu/crud.go:399` | `Delete` | 删目录 | 按引擎清理 | B2 |
| `internal/emu/createinit.go:334-460` | `setupNew` | 一次经典无头开机做初始化 | 按引擎；新引擎不装执行桥等 | B2 |
| `internal/emu/createinit.go:399` | 执行桥判断 | 宿主 Windows | 再加引擎能力 | B2 |
| `internal/emu/createinit.go:516-526` | Windows 专属步骤 | 宿主判断 | 按引擎能力 | B2 |
| `internal/emu/game_import_device.go:136` | `importPortConflict` | 源端口属于 ModAVD 就冲突 | 源是 ModAVD 实例时不算冲突 | B12 |
| `internal/emu/game_import_device.go:164-175` | `gameSource` | 只连 MuMu/雷电 | 加 ModAVD 老实例（根 + 编号） | B12 |
| `internal/gamesource/manager.go:28` | `Source.Valid` | 只认 mumu/ldplayer | 加 `modavd` | B12 |
| `internal/gamesource/manager.go:88-97` | 安装位置 | 按 kind 找控制程序 | ModAVD 按根/编号找 adb | B12 |
| `internal/gamesource/manager.go:244` | `Ready` | 等源实例的 adb | ModAVD 用本根的私有端口 | B12 |

### 3.6 `internal/adb/` 与 `internal/win/`

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/adb/identity.go:45-66` | `QemuBelongsTo` / `qemuBelongsTo` | 运行时文件 → avd.dir；否则 exe 在 emulator 下 + `hardware-qemu.ini.lock` | 按引擎：经典分支不变；新引擎只认运行时文件（§7.5） | B5 |
| `internal/adb/identity.go:73-83` | `runLockDir` / `runLockFile` | 写死经典锁 | 进 `Spec.RunLockDir` | B5 |
| `internal/adb/identity.go:108-115` | `runLockHeldBy` | 经典锁 | 按引擎；新引擎不用锁（只认运行时文件，§7.5） | B5 |
| `internal/adb/identity.go:155-164` | `EmulatorDiscoveryDir` | 读本进程 `LOCALAPPDATA` | 经典保持；新引擎由根和 spec 算出专用目录 | B5 |
| `internal/adb/identity.go:210-232` | `runningAvdDir` | 在发现目录读 `pid_<pid>.ini` | 按引擎的发现目录 | B5 |
| `internal/adb/adb.go:345` | adb 文件名 | `Platform.ADB` | 不动（宿主的） | — |
| `internal/adb/adb.go:1010-1049` | `processOnPort` / `isQemuProcessName` | 经典 qemu 名 | 两套引擎的 qemu 名 | B5 |
| `internal/win/window.go:61-102` | `emulatorWindow(s)` | 按 Qt 窗口类和标题找 qemu 窗口 | 按引擎的窗口目标；新引擎找窗口程序的主窗口 | B6 |
| `internal/win/window.go:126-143` | `EmulatorWindowsShown` | qemu PID | 引擎窗口目标 PID | B6 |
| `internal/win/window.go:147-193` | `EmulatorWindowState` | 同上 | 同上 | B6 |
| `internal/win/window.go:195-216` | `SetEmulatorWindowsVisible` | 同上 | 同上 | B6 |

### 3.7 `internal/update/`

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/update/pkg.go:615-658` | `checkEmulator` | 要求经典三个文件，扫 headless qemu 的标记 | 按引擎：经典判据不变；新引擎查它自己的文件和标记 | B3 |
| `internal/update/pkg.go:120-163` | `packageEntries` | 整个 `sdk/emulator` 是一个单元 | 新引擎在它里面就自然覆盖；在兄弟目录则要加单元 | B7 |
| `internal/update/swap.go:601-616` | `processUse` / `emulatorNames` | `qemu-system`、`emulator`、`netsimd` | 加窗口程序名和新引擎 qemu | B7 |
| `internal/update/swap.go:660-723` | `scanProcesses` | 扫 `sdk/emulator` 前缀 + 程序 | 新引擎在 `sdk/emulator` 下就覆盖；窗口程序必须算「在用」 | B7 |
| `internal/update/swap.go:820-854` | `shutdownHelper` | 只把会自己退出的帮手当可等待 | `fishtank.exe` 不是帮手：它开着就等它关，不替它结束 | B7 |
| `internal/update/swap.go:746-818` | `ensureNotInUse` / `lockForSwap` | 等模拟器和程序 | 新引擎或窗口程序开着时等它关 | B7 |
| `internal/update/updater.go:165` | 启动器存在性 | `Platform.Emulator` | 两套引擎各自检查 | B7 |
| `internal/update/native_package_darwin.go:505` | macOS 必需文件 | 经典 | **不动** | B3 |

### 3.8 `internal/report/`

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/report/collect.go:637-638` | `avdFiles` | `config.ini`、`hardware-qemu.ini`、`emulator-user.ini` | 按引擎的文件表 | B8 |
| `internal/report/collect.go:717-749` | `instanceFilesOf` | 少一个文件就报「残缺」；摘要不写引擎 | 按引擎判残缺；每台写明引擎类型 | B8 |
| `internal/report/collect.go:956-999` | `runningAndAdb` | 只找 `qemu-system*` | 加启动器和窗口程序；`-avd`/`-ports` 解析保持 | B8 |
| `internal/report/collect.go:596-601` | 硬件加速检查 | 跑 `sdk/emulator/emulator.exe -accel-check` | 按引擎的启动器 | B8 |
| `internal/report/collect.go:909-930` | 截图共享内存残留 | `SHM_videmulator<console>` | 只有经典查；新引擎跳过 | B8 |
| `internal/report/manager_log_selection.go:17-28` | 日志里的实例引用 | 正则认 `mas_`、`emulator-`、`SHM_videmulator` | 加上窗口程序/新引擎的引用 | B8 |
| `internal/report/config.go:237-265` | 模拟器/加速段 | 读 `sdk/emulator` 的 `source.properties`、`emulator-check.exe` | 按引擎读；写出实例的引擎类型 | B8 |
| `internal/report/report_darwin.go:186-202` | macOS 报告 | 经典 | **不动** | B8 |

### 3.9 `internal/guestpatch/`

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/guestpatch/guestpatch.go:22-36` | `Profile` | 按 ABI + 原文件哈希 | 加「属于哪个镜像」的字段 | B11 |
| `internal/guestpatch/guestpatch.go:82-101` | `ForABI` | 只看 `abi == x86_64` | `ForImage(image, abi, o)`：两个 x86_64 镜像不能挑错 | B11 |
| `internal/guestpatch/guestpatch.go:103-115` | `AllForABI` | 同上 | `AllForImage` | B11 |
| `internal/emu/guestfix.go:32-49` | `guestLibFixes` | 只读 `abi.type` | 读引擎/镜像身份再选补丁 | B11 |
| `internal/emu/guestbake.go:51-71` | `bakeImageID` | 按 system.img/vendor.img 哈希 | 按引擎镜像身份 | B11 |
| `internal/emu/guestbake.go:104-123` | `bakePlan` | 按 ABI | 按镜像 | B11 |
| `internal/emu/guestbake.go:130-148` | `chainSwitchPlan` | 有转译层就做 | 按镜像能力 | B11 |
| 新补丁（ModAVD/ModAVD#580） | — | 不存在 | 新 profile：新镜像、zygote 之前挂 | B11 |

### 3.10 `internal/ui/web/js/`

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/ui/web/js/forms.js:44-65` | `performanceFields` | 一套内存选项 | 按所选引擎的选项 | B9 |
| `internal/ui/web/js/forms.js:192-254` | `openCreate` | 没有引擎选项；提交 `memory_mb` 等 | 加引擎选择（后端给出额外引擎时显示），提交 `engine` | B9 |
| `internal/ui/web/js/cards.js:240-264` | `updateCard` | 标题行只有代理/商店/KSU/无头标记 | 加引擎标记（不加行），带 title/aria-label | B9 |
| `internal/ui/web/js/cards.js` | `menuItems` | 固定菜单 | 提供复制、关机整理、按应用代理和恢复已启用的执行桥；隐藏商店移植、经典 KernelSU 安装、GLES 和按键映射 | B9 |
| `internal/ui/web/js/game-import.js:61-70` | 源实例下拉 | 只有 MuMu/雷电 | 加 ModAVD 老实例行 | B12 |
| `internal/ui/web/js/game-import.js:88-109` | `origin` | 只读 `kind/index` | 带根/编号 | B12 |
| `internal/i18n/` | 译文目录 | 新中文串没有英文 | 每个新串补英文（AGENTS.md 要求，`TestCatalog` 会查） | B9 |

### 3.11 `internal/cli/`、MCP、UI 处理

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/cli/commands.go:90` | `optMemory` | 帮助里一套内存 | 帮助里写两套或写「按引擎」 | B2 |
| `internal/cli/commands.go:104-105` | `optHeadless` | 无头/带窗口 | 新引擎的「带窗口」= 起窗口程序，说明写清楚 | B6 |
| `internal/cli/commands.go:214-226` | `create` 规格 | 没有引擎 | 加 `--engine`（宿主跑不了新引擎时不进帮助） | B2/B9 |
| `internal/cli/commands.go:276-278` | `start` 规格 | 无头/带窗口 | 不改语义；补新引擎说明 | B6 |
| `internal/cli/commands.go:650-707` | `buildCreateRequest` | 不解析引擎 | 解析 `--engine`；`--resume` 的禁选项表加上它 | B2 |
| `internal/cli/commands.go:794-800` | `buildStartOptions` | 原样 | 不改 | — |
| `internal/mcp/tools.go:85` | `memoryProp` | 一套选项 | 两套的并集，按引擎校验 | B2 |
| `internal/mcp/tools.go:170-246` | `create_instance` | 没有引擎参数 | 加 `engine` | B2 |
| `internal/ui/handlers.go:60-90` | `handleCreate` | 请求里没有引擎 | 加 `engine`，未知值拒绝 | B2 |
| `internal/ui/handlers.go:200-230` | `handleUpdate` | 可以改内存/数据盘 | 引擎不可改；按能力修改数据盘 | B2/E12 |
| `internal/ui/handlers.go:336-...` | `handleStart` | 带窗口就是引擎窗口 | 新引擎带窗口 = 起窗口程序 | B6 |
| `internal/ui/handlers.go:453` | `handleOpen` | 宿主判断 | 不动（宿主的） | — |
| `internal/ui/device.go:72-230` | 截图接口 | 共享内存优先 | 都是共享内存，不分引擎（§7.6） | B5 |
| `internal/ui/shmshot_windows.go` | 共享内存截图 | 经典 | 两套引擎都用；新引擎等 A8 | B5 |

### 3.12 搜出来的其它地方

| 位置 | 函数 | 现在 | 改成 | 任务 |
| --- | --- | --- | --- | --- |
| `internal/keymap/capabilities.go:81` | `capabilitiesForProcess` | 用 `EmulatorExe()` 读能力 | 按实例引擎的启动器 | B4 |
| `internal/keymap/capabilities.go:141-142` | `diskCapabilities` 的 qemu 路径 | 经典 | 按引擎 | B4 |
| `internal/keymap/capabilities_windows.go:28-29,77` | 进程名比较 | 启动器叫 `emulator.exe`、qemu 前缀、`CurrentPlatform().QEMU` | 按引擎 qemu 名和启动器路径 | B5 |
| `internal/components/kernelsu.go:87` | kernel 路径 | `root.SystemImageDir` | 按引擎镜像目录 | B3 |
| `internal/components/kernelsu.go:337-338` | 启动器检查 | 经典 | 按引擎 | B3 |
| `internal/components/playstore.go:198-199` | 同上 | 经典 | 按引擎 | B3 |
| `internal/components/fetch.go:361` | 判断是不是根 | 经典启动器 | 两套启动器任一 | B3 |
| `internal/components/fetch.go:422` | 不是根的报错 | 经典启动器 | 两套 | B3 |
| `internal/components/platform_darwin.go:91-102` | macOS 组件文件 | 经典 | **不动** | B3 |
| `internal/emu/bridge_backing.go:72-78` | 标准镜像判断 | `root.SystemImageDir` | 仅用于经典引擎；新引擎的模块不写系统镜像 | B2 |
| `internal/emu/bridge_backing.go:173` | 角色路径 | 经典 | 按引擎 | B2 |
| `internal/emu/kernelsu.go:171-175` | 镜像目录 | `image.sysdir.1` | 新引擎走 `kernelsu_next.go` | B2 |
| `internal/emu/kernelsu.go:974` | Android 14 meta-overlayfs | 经典 | 新引擎不适用 | B2 |
| `internal/emu/installerx.go:57` | API 34 权限白名单 | 经典 | 新引擎用同一份白名单，按 API 37 重新核对过；安装走 KernelSU 模块（`internal/emu/installerx/next.go`），不写系统镜像 | B2 |
| `internal/emu/playstore.go` | Play 商店 | 经典镜像 | 新引擎镜像自带商店，不移植 | B2 |
| `internal/emu/gles32.go` | 客体属性覆盖 | 经典 | 新引擎按镜像决定 | B11 |
| `internal/emu/regional.go:356` | Android 14 语言属性 | 经典 | 新引擎按 API 决定 | B2 |
| `internal/emu/ime.go:208-214` | 宿主输入法 | 宿主判断 | 按引擎能力 | B2 |
| `internal/emu/syncio.go:48-57` | 空闲状态表写到启动器目录 | 经典目录 | 按引擎目录；新引擎第一版可能不带 | B4 |
| `internal/emu/appproxy.go:221-222` | 代理 daemon 按 ABI | `CurrentPlatform().GuestABI` | 实例镜像的 ABI | B11 |
| `internal/emu/appproxy.go:550` | 同上 | 同上 | 同上 | B11 |
| `internal/emu/logs.go:230,297,384` | adb/CLI 路径 | 宿主 | **不动** | — |
| `internal/emu/capture_policy.go:82` | CLI 路径 | 宿主 | **不动** | — |
| `internal/emu/crash_archive.go:82` | CLI 路径 | 宿主 | **不动** | — |
| `internal/update/images_windows.go:56` | 更新时的镜像占用 | 列 `sdk/emulator` 三代目录 | 新引擎在它里面就覆盖 | B7 |
| `internal/usage/usage.go:152` | 数据盘文件的统计 | 只认经典盘名 | 加上新引擎的盘名（`Spec.DataDisk`） | B10 |
| `internal/instsettings/instsettings.go:221-224` | 数据盘预读说明 | 经典盘名 | 按引擎选覆盖层 | E11 |

## 4. 按任务分组

每一项都能单独开 PR。行号见 §3。

### B2 引擎标记和建实例

- `engine.Spec` 的新引擎数据；`root.InstanceEngineKey`；`instanceKeyOrder`。
- `avd.Instance.Engine`、`avd.Create` 的 `Engine` 选项、按引擎的 target/镜像/`ramSize`/`trampoline.force_version`；非经典才写元数据。
- 内存选项按引擎；新引擎只在配置里写数据盘大小，盘由引擎第一次开机自己建，管理器建完核对（§7.4）。
- 仅在同类型之间复制，保留实例的 `engine` 键和新引擎密钥盘的后备链。
- 新类型建完文件后，实例是「新建还没做完（等初始化）」，不是普通的已关机实例：复用经典新建被打断时的状态和 `create --resume`；`--resume` 对新类型报「这个版本还不能初始化新引擎的实例」，B5 接上开机后再按经典在新建流程里初始化（§7.17）。
- 新引擎未指定容量时默认 `auto`；已有的 `manual` 实例不擅自改模式。经典逻辑不动。
- 任何会让新类型实例开机的入口在 B4、B5 完成之前都拒绝，报「这个版本还不能开新引擎的实例」，且在动文件、覆盖层、状态之前拒绝。
- CLI/MCP/UI 的 create 参数透传（UI 显示在 B9）。
- 完成标准：经典实例新建出来的 `config.ini`、`mas_<i>.ini`、`mas-avd.json` 与改动前逐字节相同（金样）；新引擎实例带正确的键和镜像路径。

### B3 组件和自编版判定

- `Platform` 收缩后的组件表：经典系统镜像行不变，新引擎镜像按需下载（`create` 不下载，返回 `not_ready`，见 §7.16）。
- `EmulatorPresent` / `EmulatorSelfBuilt` / `Components` / `MissingFor` 按引擎。
- 开机前的两道组件检查用同一个实例引擎：`prepareLaunch`（`internal/emu/launch.go`）和 `precheckBeforeLaunch`（`internal/emu/check.go:99`）都取 `MissingFor(inst.Engine)`，不能一道按实例、一道按默认经典；验收用「只有 API 37、没有 API 34 的根」锁住。
- 自编版判据按引擎：经典仍是 headless qemu 里的标记；新引擎读 `engine-next\modavd-engine.json` 并核对里面记录的文件 SHA-256（§2.7）。
- `update.checkEmulator` 同样按引擎检查。
- 完成标准：只有经典实例的根，`check` / `components status` 与改动前一样；有新引擎实例时才要求 API 37 镜像。

### B4 启动参数和环境

- `buildLaunchArgs` 分派：经典分支原样；新引擎分支（`-no-netsim`、`-no-audio`、`-feature` 组、`-renderer-features`、一个 `-qemu` 透传值、`virtio-blk-pci` / `virtio-balloon-pci,free-page-reporting=on` 等，具体值后续任务定）。
- `-memory` / `-lowram`、`hw.ramSize` 纯数字、永远 `-no-window`、永远 `-share-vid`（截图共享内存：新引擎的控制台没有 `screenrecord webrtc start`，随包的截图库没法像在经典引擎上那样按需让它开，所以开机就带；上机量过，开着的 CPU 开销在波动范围内）。
- `prepareLaunch` 的组件检查按实例引擎的 `MissingFor`；第二道 `precheckBeforeLaunch` 的组件检查见 B3。磁盘步骤按能力。
- `emulatorEnv` 的按根 `LOCALAPPDATA` / `ANDROID_TMP`。
- 完成标准：经典参数金样不变；新引擎参数有单独金样；环境有单测。

### B5 进程认领、状态和关机

- `engine.Spec` 的运行锁/发现目录；`adb.QemuBelongsTo` 按引擎。
- `scanQemuOf`、`isQemuName`、`findQemu`、`instanceInfo`、`StopTargets`。
- 关机：控制台回复 + 进程退出；窗口程序一起收。
- 新类型的新建初始化：接上开机后，照经典在新建流程里跑初始化（§7.17）；`create --resume` 对新类型可用。
- 完成标准：假进程表测试覆盖「本根」「别的根」「同名不同端口」「PID 复用」；不碰真实进程。

### B6 管理器起窗口程序

- 起 `fishtank.exe @<avd 名> -fishtank <控制台端口> -adb-server-port <这个根的 adb server 端口> -verbose`（`sdk\emulator\fishtank.exe`，和经典引擎共用 Qt），环境与引擎同一套（`ANDROID_ADB_SERVER_PORT` 已在其中）。
- 记录 PID/创建时间，只按它收；关窗口 = 安全关机。
- 窗口显示/隐藏、开机遮罩、键盘映射、`--window` 语义都改为对准窗口程序。
- 完成标准：窗口操作全部走目标 PID；没有窗口程序时 `--window` 的报错清楚。

### B7 更新时判断在用

- 更新进程扫描覆盖新引擎目录、qemu、启动器、窗口程序；`fishtank.exe` 不算会自动退出的帮手。
- `checkEmulator` 两套引擎都要完整；`sdk\emulator` 的原子换目录策略不变。
- 完成标准：窗口程序开着时更新返回 busy 并等它关；关掉后更新成功。

### B8 问题包

- 实例文件表按引擎；摘要写引擎类型；运行进程段收启动器、qemu、窗口程序。
- 配置段按引擎读 `source.properties` / 加速检查。
- 完成标准：经典问题包内容不缩水；新引擎实例的问题包里能看到引擎类型和镜像。

### B9 界面

- 新建对话框的引擎选择（有额外引擎时）、内存选项跟着引擎变；卡片上的引擎标记（不加行）；不支持的菜单项不显示。
- 中文串补英文。
- 完成标准：Node 测试（`scripts/test_*.mjs`）通过；没有额外引擎时界面与现在一样。

### B10 磁盘工具按类型

- 各入口在打开盘文件或发起客体命令前检查能力。新引擎开放信息、整理、回收和预读。
- 新引擎支持 `set --data-gb` 和自动扩盘（E12，见 §7.10）；下载盘在 E10 开放。
- 用假 qemu-img 验证盘名和核对顺序，保留不支持的操作不会改盘的测试。

### B11 客体补丁按镜像选

- `guestpatch.Profile` 带镜像身份；`ForImage` / `AllForImage`；`guestfix` / `guestbake` 传引擎镜像。
- 新镜像的新补丁（ModAVD/ModAVD#580）在 zygote 之前挂。
- 完成标准：两个 x86_64 镜像的测试各自只拿到自己的补丁；哈希不符时安全地不挂。

### B12 导入源加老实例

- `gamesource.Source` 加 `modavd`（根 + 编号）；`gameSource` 连本根端口；导入端口冲突例外；UI 下拉加行。
- 开机前的资源检查单列，不塞进导入：现在的导入入口要求目标实例已经开着，所以「内存、磁盘不够时开机前拦下」属于开机路径的检查，错误里要给出缺多少、要多少的数字。
- 导入结果提示要重新登录（数据换到新实例后账号要重新登录）。
- 完成标准：假 adb 测试两个源；不启动真实模拟器。

## 5. 单测怎么做

### 5.1 经典逐字节不变

在**任何改动之前**（第一个 PR 里）录金样，之后每个 PR 都跑：

- 启动参数：`buildLaunchArgs` 的完整返回值。覆盖：无头/带窗口 × 有声/无声 × 有/无 `-save-path` × 有/无 qemu extra × 3072/4096/6144/8192。现有的 `internal/emu/launch_test.go:28-109` 已经锁了一部分，新测试补全组合。
- `config.ini`、`mas_<i>.ini`、`mas-avd.json`：在临时根里用固定的 `avd.CreateOptions` 新建，再读原始字节。现有的 `internal/avd/avd_test.go:489-550` 是拿生产快照比，新金样锁「当前 HEAD 的输出」。`mas_<i>.ini` 的 `path=` 含临时目录，比较前只替换这一行。
- 组件/检查输出：`root.Components()`、`emu.Check` 的关键字段（不锁整段 JSON，锁名称、顺序、Installed）。
- 金样内嵌在测试文件里（本分支的 `internal/emu/classic_golden_test.go`、`internal/avd/classic_golden_test.go`），或放进 `internal/emu/testdata/`、`internal/avd/testdata/`；测试只读这些，不读真实根。

判定方式：先证明金样在**未改动的 HEAD** 上通过，再在改动后跑同一个测试。任何字节变化都必须在这个 PR 里解释，不能顺手更新金样。

### 5.2 假执行器和临时根

沿用现有的注入点，不新造一套：

- 进程扫描：`qemuScan`（`internal/emu/status.go:24`）、`listQemuProcesses`（`internal/emu/manager.go:227`）、`startFindQemu`（`internal/emu/start.go:108`）、`waitBootFindQemu`（`internal/emu/start.go:1063`）。
- 启动：`startEmulator` 的 `spawn` 参数（`internal/emu/launch.go:369-370`）。
- 磁盘/克隆：`cloneRunQemuImg`、`cloneDiskFree`（`internal/emu/clone.go:68-72`）、`volumeFileSystem`（`internal/emu/disk.go:386`）、`hostDiskFree` / `hostAllocated`（`internal/emu/autogrow.go:52-55`）。
- 假 adb：`MODAVD_EMU_FAKE_ADB`（`internal/emu/portplan_test.go:35` 的说明）。
- Windows 窗口：`internal/win/wintest/fakeemu_windows.go`。
- 临时根：`testutil.TempDir(t)` 或 `t.TempDir()`；需要固定路径格式时用 `t.Setenv("MODAVD_TEST_TMP", ...)`。

新引擎的测试用同样的注入点，加一个 `engine.Spec` 表驱动测试。

### 5.3 引擎解析和描述表

- `engine.Of`：键不存在、`"classic"`、`"next"`、大小写、非字符串、未知值。
- `engine.For`：每个宿主行的 `ok`（新引擎在非 Windows 上 `ok=false`）；每个 spec 的目录、启动器、qemu、镜像目录、目标 API、数据盘名、运行锁互不混淆；新引擎 v1 的能力位全部是关的除窗口。
- `root.CurrentPlatform()`：三行平台表仍然各自正确（尤其 `darwin/arm64`）。

### 5.4 进程认领

表驱动，全部用假 `host.Process` / `win.Process`：

- 运行时文件 `avd.dir` 是本根实例目录 → 认领。
- 是别的根的同编号实例 → 不认领。
- 运行时文件比进程旧（登记时间早于当前进程启动时间，PID 复用）→ 旧登记被拒绝，不认领。
- 没有运行时文件：经典看锁 + 可执行文件路径；新引擎不认领（§7.5 只认运行时文件）。
- 同名 qemu、不同 `-ports` → 不认领。
- 窗口程序的 PID 记录被别的进程复用 → 按创建时间拒绝。

### 5.5 不碰真实根和正在跑的模拟器

- 不设 `MODAVD_ROOT` 指向真实根；测试里不调用 `root.Resolve` 的真实路径分支。
- 不启动真实 `emulator.exe` / `qemu` / `ModAVD.exe` / 窗口程序；所有执行都经过注入的假函数。
- 文件系统只碰 `t.TempDir()`。
- 需要真实进程的测试（如果有）必须显式 skip，除非设了专用环境变量，并且用本测试二进制假扮进程（`internal/adb/identity_test.go:482` 的做法）。

## 6. PR 先后顺序

第一个 PR 严格是「只引入类型、只有经典实现、行为不变、带金样」：

| # | PR | 内容 | 主要文件 | 依赖 |
| --- | --- | --- | --- | --- |
| 1 | 引擎类型骨架 | `engine.Spec`/`Kind`/`Of`/`For` 只有经典；`avd.Instance.Engine` 只读；`emu.engineOps` + `classicOps`；金样测试；**不写任何新键、不暴露新引擎** | `internal/engine/engine.go`、`internal/engine/engine_test.go`、`internal/avd/avd.go`、`internal/root/root.go`（只加常量/键序）、`internal/emu/engine.go`、`internal/emu/classic_golden_test.go`、`internal/avd/classic_golden_test.go` | 无 |
| 2 | B2 引擎标记和建实例 | 新引擎 spec、`CreateOptions.Engine`、按引擎模板、内存、数据盘交给引擎、复制（同类型）、参数透传 | `internal/engine/`、`internal/avd/avd.go`、`internal/emu/crud.go`、`internal/emu/clone.go`、`internal/emu/types.go`、`internal/cli/commands.go`、`internal/mcp/tools.go`、`internal/ui/handlers.go` | 1 |
| 3 | B3 组件和自编版判定 | 组件表、按需镜像、自编标记 | `internal/root/platform.go`、`internal/root/root.go`、`internal/root/components.go`、`internal/components/*.go`、`internal/emu/check.go`、`internal/update/pkg.go` | 2 |
| 4 | B4 启动参数和环境 | 参数分派、环境、内存/lowram | `internal/emu/launch.go`、`internal/emu/launch_next.go`（新）、`internal/emu/syncio.go`、`internal/emu/launch_test.go` | 2 |
| 5 | B5 进程认领、状态和关机 | 认领、状态、关机语义 | `internal/adb/identity.go`、`internal/adb/adb.go`、`internal/emu/manager.go`、`internal/emu/status.go`、`internal/emu/stop.go`、`internal/emu/start.go` | 4 |
| 6 | B6 管理器起窗口程序 | `fishtank.exe`、PID 记录、窗口/遮罩/键映射 | `internal/emu/window.go`、`internal/emu/overlay_windows.go`、`internal/emu/launch.go`、`internal/emu/manager.go`、`internal/win/window.go`、`internal/ui/handlers.go` | 5 |
| 7 | B7 更新时判断在用 | 进程扫描、更新包检查 | `internal/update/swap.go`、`internal/update/pkg.go`、`internal/update/updater.go` | 6 |
| 8 | B10 磁盘工具按类型 | 全部磁盘入口先查能力 | `internal/emu/disk.go`、`internal/emu/datagrow.go`、`internal/emu/autogrow.go`、`internal/emu/autotrim.go`、`internal/emu/dldisk.go`、`internal/emu/prefetch.go`、`internal/emu/dataprefetch.go`、`internal/cli/commands.go` | 2 |
| 9 | B11 客体补丁按镜像选 | 镜像身份 + 新补丁 | `internal/guestpatch/guestpatch.go`、`internal/emu/guestfix.go`、`internal/emu/guestbake.go`、`internal/vkfix/` 或新补丁包 | 4 |
| 10 | B8 问题包 | 引擎类型、文件表、进程段 | `internal/report/collect.go`、`internal/report/config.go` | 5 |
| 11 | B9 界面 | 新建选项、卡片标记、菜单、译文 | `internal/ui/web/js/forms.js`、`cards.js`、`internal/i18n/`、`internal/ui/handlers.go` | 2, 6 |
| 12 | B12 导入源加老实例 | gamesource + 导入 UI | `internal/gamesource/manager.go`、`internal/emu/game_import_device.go`、`internal/ui/web/js/game-import.js` | 5 |

顺序的理由：先把类型和读路径立住（1），再让新实例能被建出来（2）；组件（3）是第一次建新类型的前提；启动参数（4）和进程/关机（5）是新实例能跑起来的最小闭环；窗口（6）之后才轮到更新占用（7）；磁盘（8）和客体补丁（9）可以并行；问题包（10）依赖进程识别；界面（11）最后，因为它在开关后面；导入源（12）独立。

## 7. 拿不准的地方

17 条都已由维护者定下。下面只写结论和要紧的理由，后面任务按这里做，不再另定。

### 7.1 引擎字面量和显示名

**已定：`"next"`**（做法 A）。短、稳定；读的时候接受别名（正式名字定了以后旧值继续认），写只写 `"next"`。显示名随时可改，不影响文件；真改名时再做迁移。

### 7.2 新引擎目录

**已定：`sdk\emulator\engine-next\`**（做法 A，现有引擎目录下的子目录）。这样 `update` 的原子换目录、进程扫描和包校验都直接覆盖它。引擎从这个位置能不能正常起，要在组包时上机核一次；不行就改成兄弟目录 `sdk\emulator-next\`（那要同时改更新单元、镜像占用扫描、进程前缀和包清单）。

### 7.3 描述类型放哪、怎么拆

**已定：`internal/engine` 放纯数据，行为留在各包分派**（做法 A）。接口包打天下（做法 B）会让 `engine` 依赖 `emu`/`avd`/`host` 成环；两份描述用表驱动测试保证一致（同一组 kind 必须都在）。

### 7.4 新引擎的数据盘格式和创建者

**已定：不由管理器建，让引擎第一次开机自己建**（做法 C）。引擎会建一个稀疏的 `userdata.img`，再叠一层 qcow2，数据实际写在 qcow2 里。管理器只在配置里写大小（`disk.dataPartition.size`），引擎建完后核对声明大小和 `userdata.img` 是不是稀疏的。磁盘工具的范围见 §7.10。

### 7.5 新引擎的进程认领

**已定：只认运行时文件**（做法 A）：`pid_<pid>.ini` 的 `avd.dir` 指向本根实例目录才认领；照旧核 PID 还活着、登记早于当前进程启动时间就拒绝（同一个 PID 留下的旧登记，防 PID 复用），默认「不是自己的」。要有「旧登记被拒绝」的测试（§5.4）。

理由：新引擎的发现目录是按根隔离的（每根专用的 `LOCALAPPDATA` / `ANDROID_TMP`），出现在这个目录里的登记一定属于这个根。不加管理器自己的启动记录（做法 B）：多一套要写、要清，管理器自己死掉还会留下脏记录。按可执行文件 + 命令行认（做法 C）会把别的根的同编号实例认成自己的，是最危险的错误。

### 7.6 新引擎的截图

**已定：新引擎的共享内存**（做法 C）。共享内存在引擎里实现，名字和格式跟经典一样（`SHM_videmulator<console>`，ModAVD/ModAVD#576 的 A8），管理器和截图库都不用分引擎。A8 做完之前暂时不可用，不做 adb `screencap` 当退路（慢，约 1 帧每秒，还占 adb）。

### 7.7 窗口程序和它的窗口匹配

**已定：`fishtank.exe` 和经典引擎放在一起**（`sdk\emulator\`，共用经典引擎的 Qt 库），不放新引擎目录；窗口按 PID + 主窗口（无 owner、非 tool/popup）找，`win` 的匹配器按引擎给：经典 Qt 规则不变，新引擎只认 PID 的主窗口。

理由：窗口程序复用经典引擎已有的 Qt 运行时，不用在新引擎里再带一份；放在 `sdk\emulator` 单元里，更新的进程扫描也自然覆盖它。按 PID 找窗口比按标题稳，窗口程序自己弹的对话框要排除。

#### 现有窗口功能在新引擎上的取舍（B6）

窗口程序按 `<root>\avd\.mas_<i>.window`（PID、创建时间、引擎）认，只按 PID + 创建时间收。管理器重启后重新核对：程序路径是 `<sdk>\emulator\fishtank.exe`、命令行里有 `@mas_<i>` 和 `-fishtank <控制台端口>`、启动时间不早于引擎；有一条对不上就当没有，不动它。

| 功能（入口） | 新引擎上 |
| --- | --- |
| 带窗口开机（`start --window`、管理器开机） | 照做。引擎照旧无头起，随后起窗口程序，不等开机完成。窗口程序起不来（文件不在、马上退出）只警告，实例照常无头运行。 |
| 给运行中的无头实例接窗口（`start --window`、`window <i> show`） | 照做。已经有窗口就不重复起。 |
| 显示 / 隐藏窗口（`window <i> show\|hide`、老板键、托盘退出前恢复） | 照做，对象是窗口程序的主窗口（按 PID，无 owner、非 tool/popup）。 |
| 运行中转为无头（`window <i> detach`、管理器「后台运行」） | 只结束记下的窗口程序，引擎不动。不能给窗口发关闭消息：那会让客体关机。 |
| 排列窗口（`/api/windows/arrange`） | 照做，按窗口程序的 PID 排列它的主窗口。 |
| 键位映射（开机时的 `MODAVD_KEYMAP_*` 环境） | 照做，环境交给窗口程序。 |
| 开机遮罩（`__bootoverlay`） | 照做，对象是窗口程序：按它的 PID 找主窗口（不盖工具栏），主窗口晚出现就等（有限时）。标记头部仍记 qemu（开机守护按它恢复），窗口条目记窗口程序。窗口一直不出现就照经典起不了遮罩时处理：开机照常，记一条日志。 |
| 窗口状态采样（开机守护的窗口行、`EmulatorWindowState`） | 不采样：QEMU 自己没有窗口，照经典的办法会记成无头。`--overlay-only` 守护的内存记录里不带窗口状态（§3.3c）。 |
| 关窗口 | 窗口程序做安全关机，管理器当正常关机：开机期间关窗口算「已取消」，不算启动失败；状态如实变化。 |
| 管理器关机、强制关机、删除实例 | 照 B5 关引擎，然后等窗口程序自己退出；超时还在，只按记下的 PID 结束它。删除时 qemu 已关，同样按记录收掉。 |

#### E33 第一步：先发认得新布局的更新器（Windows）

旧包仍按原布局核对经典引擎；可以继续使用同级的 fishtank.exe。独立窗口使用
`<sdk>/emulator/window/fishtank.exe`，保持在同一个更新交换目录内。包清单还是 schema 1，
其中 `window.file` 明确写成 `window/fishtank.exe`，`window.size` / `window.sha256`
与 `files` 中该文件一致。校验仍覆盖整包所有文件，并另外检查独立窗口的基本运行库、插件和资源。
有经典文件则仍必须通过完整的经典检查；没有经典时须有已核验的 Next 引擎和共享的盘工具、启动预读程序。
独立目录已声明却不完整时不回退旧路径；没窗不妨碍无头运行。

当前打包不改。要发布不带经典引擎的包，先发布仍是旧布局、但含兼容更新器的一版；仍在旧更新器上的用户
要先升兼容版，或在维护方给出完整安装迁移路线后再切换。整目录交换、回滚、进程占用和各项校验都保留。

### 7.8 预览开关

**已定（12-14 更新）：新引擎第一版直接放开，不另加开关**：宿主支持它（第一版只有 Windows）就可用，名字里的「预览」保留。`PreviewOnly` / `MODAVD_PREVIEW_ENGINES` 这套机制留着给以后的引擎：标了 `PreviewOnly` 的引擎仍要开关打开才出现在入口和帮助里，`RootInfo.preview_engines` 表示页面有没有额外引擎可显示。原来的做法 A（编译期默认关，环境变量打开）以后再用。

### 7.9 内存选项

**已定：新引擎内存 `1024–8192 MB`（任意整数），预设 `{1024, 1536, 2048, 3072, 4096, 6144, 8192}`，默认 6144**（做法 A）。默认值就在选项里，`MemoryFor` 和校验不用特殊处理（做法 B 会）。

### 7.10 磁盘工具的范围

新引擎支持 `Info`、`Compact`、`Trim`、`DownloadDisk`、`Prefetch` 和 `Grow`。

**E12** 首次建盘仍由引擎负责。已有盘的 `disk.dataPartition.size` 只表示目标；新引擎不会按它放大已有的 qcow2。关机时保存容量/模式前用同一套只读文件系统、快照和空间预检。冷启动持有启动锁时，管理器先应用自动容量，再比较 qcow2 头和目标。需要扩大时，用同目录副本，只对副本运行 `qemu-img resize`。核对容量、相对后备链、`check` 和 `compare`（原有数据相同，新增区域为零），刷盘后原子替换。原始稀疏盘和密钥盘不改，后续整理保留扩大的逻辑容量，复制不带临时副本。

宿主仅扩容失败时保留目标，按原容量启动，并在 `data_growth` 记录扩容中/待扩容、实际容量和最近失败原因。在明确原盘损坏、发生变化或请求取消时不贸然开机。待扩容目标可以改回 qcow2 实际容量，不会缩盘。新引擎的手动容量以及旧实例的手动模式不自动改写。

API 37 Play 镜像的 `fstab.ranchu` 指定 ext4 和元数据加密。开机后用 `su 0` 查实际挂载到 `/data` 的可写 ext4 设备，不对裸盘操作。用 `blockdev` 和 `tune2fs` 比大小，必要时再次核对挂载后运行 `resize2fs`，重读大小和可用空间。不开 KernelSU 时不改盘；导入游戏在冷启动后重新检查实际可用空间。

宿主替换成功先记 `guest_pending`，不把虚拟容量当作客体扩满。`data_growth.actual_bytes` 始终为 qcow2 逻辑大小（也是设置时防缩盘的下限）；`device_bytes` 是客体映射设备，`guest_bytes` 是实测 ext4 块数乘块大小，均不同于 `data_space` 的可用空间。未扩满分别报 `guest_partial` 或 `guest_failed`，一般失败下次仍可重试。只有实测落在特定旧建盘布局的首个新备份组边界，且 `resize2fs` 返回对应的参数错误，才报 `guest_limited` 和 `guest_limit_bytes`。后续开机仍重新读取设备、容量和布局，全部吻合才跳过相同请求。关机后重新设置相同目标可显式重试，扩满后清除提示。该限制不用于预先截断目标，不修写已挂载的文件系统元数据。

**E1** 按 `Spec.DataDisk` 读取 `userdata.img.qcow2` 的逻辑大小、宿主占用和稀疏属性，单独报告稀疏的 `userdata.img`。命令行的 `DiskInfo` 只在关机且取得启动锁时运行只读的 `qemu-img check`。页面的 `DiskDetails` 只读文件头和宿主属性，不取启动锁，也不运行 `qemu-img`。

**E8、E9** 开放关机整理、开机后手动和自动回收。整理沿用经典引擎的检查和替换流程，新引擎还要求原盘和临时盘都用相对名 `userdata.img`、格式 raw。替换前用 `qemu-img info --backing-chain` 核对临时盘。回收通过 KernelSU 的 `su 0` 按 `/data` 的挂载设备检查 discard，再请求 `sm idle-maint run`，沿用 [trim 的异步契约](../../internal/emu/TRIM.md)。

**E11** 支持数据盘和启动预读。开机后的启动预读先于自动回收，后者沿用经典的 24 小时间隔。

**E10** 支持下载盘。客体脚本在 API 37 镜像上不用改：loop 盘、overlayfs 和 `su 0` 都能用（12-16 上机，四个视图都挂上）。开机后的下载盘步骤在自动回收之后，不受首次设置跳过回收的影响；没有 root（Play 镜像关了 KernelSU）或这次开机要 KernelSU 重启时不做。

### 7.11 `Platform` 字段是立即删还是留别名

**已定：先收缩成宿主字段，旧的 `Root.EmulatorExe()` 等留作经典兼容层**（做法 B），最后一个 PR 删。这样每个 PR 都能单独编译、单独回退；一个 PR 删光（做法 A）diff 大、回退难。

### 7.12 组件是每引擎一行还是合并

**已定：`Components()` 默认经典，另加 `EngineComponents(kind)`**（做法 A），新引擎镜像按需。这样 AUTO-MAS 看到的根不变，只有经典实例的根不会显示新镜像缺失（做法 B 会）。

### 7.13 克隆跨类型

**已定：拒绝，只能同类型**（做法 A）。允许并转换（做法 B）要重建磁盘、改镜像路径，等于迁移，不是克隆。

新引擎支持同类型复制。密钥盘 `encryptionkey.img.qcow2` 保留指向镜像目录的后备链，数据盘保留实例内的相对后备路径。

### 7.14 `trampoline.force_version` 什么时候写

**已定：只在新建时写**（做法 A），开机前不核对、不补写。

### 7.15 旧管理器打开新实例

**已定：接受，文档提醒同一个根不要混用新旧管理器**（做法 A），同时 B2 就写 `engine` 键和 `target=android-37.0`，让旧管理器至少因为镜像不匹配而失败。不靠「旧引擎会拒绝不认识的键」这种赌法（做法 B）：旧二进制改不了，没有完美的修法。

旧版管理器不认识新类型，会把正在运行的新类型实例显示成「已关机」（12-13 上机看到的：它按经典的方式找进程，认不到新引擎的进程）；不为它做兼容，靠用户自己不在同一个根里混用新旧管理器，退回旧版本之前要先删掉新类型实例。我们要保证的是升级场景里不出现这种情况，用户看到时以新管理器的状态为准。

### 7.16 API 37 镜像由谁下载

**已定：`create` 发现镜像缺失就返回 `not_ready`**，附上 `components fetch --engine next` 的建议，管理器界面在用户确认后发起下载（做法 A）。下载入口在 B3，界面提示在 B9。`create` 不自己边下边建（做法 B）：那要在 create 里处理超时、取消和许可协议。

### 7.17 新类型什么时候初始化

**已定：新类型也在新建过程中做初始化，和经典一样**，不留到用户第一次开机时再做。开机要等 B4、B5，所以现在的落法是：

- B5 接上开机以后，新类型的新建流程照经典一样在新建过程里跑初始化。
- 在这之前（B2）：新类型建完文件以后，实例处在「新建还没做完（等初始化）」的状态，不是普通的已关机实例。优先复用经典新建被打断时用的那套状态和 `create --resume`；现在 `--resume` 对新类型报清楚的错（这个版本还不能初始化新引擎的实例），B5 来接。

### 7.18 上机时看到的其他已知限制

12-13 第一次上机，主流程都通；下面这些不影响使用，先记下来：

- 不带 `--headless` 开机时没有「窗口还不支持」的提示：新引擎自己永远不带窗口，窗口程序由另一个分支（B6）在做，这一版不管。
- 开机前检查里「模拟器版本」显示的仍是经典引擎的版本：检查还只有经典那一份，留给 B3 按引擎分开。

## 8. 风险

按严重程度：

1. **经典参数/配置被顺手改掉。** 共享函数一改，所有实例都受影响。对策：经典分支不搬家、金样测试、每个 PR 都跑。
2. **进程认错误根。** 最坏是关掉另一个根的同编号实例，或把它的 qemu 登记到本根 adb。对策：认领只认强证据，默认否定；`adb.QemuBelongsTo` 的规则逐条测试。
3. **共用发现目录被新引擎清掉经典登记。** 对策：启动器、qemu、`crashpad_handler`、窗口程序全部显式设按根的 `LOCALAPPDATA`；测试检查每个子进程的环境。
4. **更新把新引擎目录换掉，或窗口程序开着时更新。** 对策：新引擎放在 `sdk\emulator` 单元里；窗口程序算「在用」，等它关。
5. **macOS 行被弄坏。** `Windows()` 不能再看 `QemuDir`；`check_darwin`、`identity_darwin`、`DarwinComponents`、`report_darwin` 全部按经典保留并测试。
6. **元数据写入改变经典 `mas-avd.json` 的字节。** 对策：经典不写 `engine`；`instanceKeyOrder` 只对存在的键生效；金样。
7. **两个 x86_64 镜像选错客体补丁。** 对策：补丁带镜像身份，最终仍用原文件 SHA-256 校验；选错时安全地不挂。
8. **`hw.ramSize` 纯数字和 `M` 后缀混用。** 读取函数两种都认，写入按引擎；测试锁住。
9. **窗口/截图目标还是 qemu PID。** 新引擎 qemu 没有窗口，所有窗口操作必须对准窗口程序。
10. **以后再用预览开关时只挡了界面。** CLI/MCP/HTTP 也要拒绝，否则等于没挡。
11. **测试碰到真实根或真实模拟器。** 只用 `t.TempDir()` 和注入点；真实进程测试默认 skip。
12. **同名进程。** 两套引擎的启动器都叫 `emulator.exe`，qemu 都叫 `qemu-system-x86_64.exe`：任何按名字判断的地方都要改成按路径/证据判断。
