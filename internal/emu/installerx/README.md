# 系统应用安装器

负责随包 `InstallerX-Revived` 在两种引擎上的部署。经典引擎校验载荷、探测已装版本、生成部署脚本、读写 `pending`/`parked` 状态标记，以及在线/离线恢复和还原原版系统安装器。新引擎把它做成一个 KernelSU 模块，不改系统镜像。

## 入口与文件

- [service.go](service.go) / [payload.go](payload.go)：`Service` 依赖回调定义、权限白名单与载荷/清单校验，两种引擎共用。
- 经典引擎：
  - [install.go](install.go)：部署流程与安装结果判定。
  - [state.go](state.go)：`pending`/`parked` 状态标记读写与覆盖层归档。
  - [recovery.go](recovery.go)：异常后的在线/离线恢复与原版还原流程。
- 新引擎（Windows，Google Play 镜像）：
  - [next.go](next.go)：开机前决定这次用哪个安装器，开机后核对、暂存模块和记录结果，换回时清理。
  - [next_module.go](next_module.go)：生成模块、一次往返的客体探测、清理命令。
  - [next_postfs.sh](next_postfs.sh) / [next_completed.sh](next_completed.sh)：模块在 `post-fs-data` 和开机完成时跑的脚本。

## 新引擎怎么装

安卓要求系统里恰好有一个应用安装器，特权应用要的特权权限必须都在白名单里，两条不满足系统进程就起不来。`PackageManagerService` 在 `system_server` 启动时扫描 `/system/priv-app`、读 `/system/etc/permissions`，所以模块在更早的 `post-fs-data` 挂载，挂在 init 的挂载命名空间里，zygote 和 `system_server` 都能看到。

1. 文件放进只读 tmpfs，核对 SHA-256。
2. 先给 `/system/etc/permissions` 叠一层，只多一个白名单文件，单独存在时没有作用。
3. 再给 `/system/priv-app` 叠一层：同一次挂载里加上 `InstallerXRevived`，并用 whiteout 遮住 `GooglePackageInstaller`，任何时刻都不会有两个或零个安装器。

InstallerX 用自己的目录，不占原版的路径：安卓按路径缓存解析结果，只比较修改时间，占了原版路径，换回后会读到错的缓存。

- 管理器用内核参数 `modavd.installer=<模块 ID>` 点名，没点名模块什么也不做。换回安卓自带的、关闭 KernelSU、旧版管理器开机都走这条路。
- 模块 ID 是脚本、APK 和白名单合在一起的摘要。换模块时新旧两个 ID 都点名，避免中间有一次用原版开机（安卓会因此删掉 InstallerX 的设置）。
- 已装的模块什么时候换成整包里的：
  - InstallerX 的 APK 不同：用户再选一次 InstallerX 才换。
  - APK 相同，只是脚本或白名单不同：跟着管理器走，开机后暂存，下次冷启动生效，不多重启。
  - 已装的模块不支持当前系统镜像：不管 APK 是否相同都换，当场重启一次。整包里也没有支持的才记为失败；以后的管理器带来支持的模块时自动再试。
  - 模块文件损坏（`failed payload`）：先记为失败，用户再选一次 InstallerX 时重装。
- 失败退回：挂载前写标记，开机完成后删掉。`system_server` 起到第 3 次还没开完机，就在同一次开机里撤掉挂载并重启 zygote，正在启动的那次可能已经扫描过旧目录；90 秒没开完机的记为失败，下次开机不挂。管理器看到失败后写进记录，不再点名，直到用户重新选择。
- 权限文件读不出来也会让 `system_server` 反复重启，[kernelsu_next_state.sh](../ksu/kernelsu_next_state.sh) 会修，最多要到第 5 次才起得来。所以每次出现这种报错就从头数，不算在 InstallerX 头上。
- 没开完就被关掉、又没有失败迹象的开机，连续三次以后有一次用原版，开完机重新计数。
- 记录在实例目录的 `modavd-installer.json`，和数据盘放在一起，复制实例时一起带走。

更换 InstallerX 版本或系统镜像时，按新镜像 `framework-res.apk` 里的 `protectionLevel` 重新核对 `PermissionsXML`，再改 `PinnedSHA256`、`PinnedVersion` 和脚本里的镜像版本。

换系统镜像还要顾到已有实例，它们第一次用新镜像开机时，里面仍是旧模块：

- 新镜像和支持它的管理器一起发布：这次开机先用原版，换好模块后重启一次，InstallerX 自己的设置丢失。
- 想保住设置，就在换镜像之前的一个版本里让脚本同时认新旧两个镜像版本。实例用旧镜像开过一次机就会换上新脚本。

## 边界

- 不导入 `modavd/internal/emu`；何时允许执行、是否先停实例以及重启顺序由根包 [bridge.go](../bridge.go)、[start.go](../start.go)、[afterboot.go](../afterboot.go)、[afterboot_next.go](../afterboot_next.go) 和 [facades.go](../facades.go) 决定。
- 新引擎暂存模块用 [ksu](../ksu/) 的 `InstallModule`，由根包传入。

## 验证

```bash
go test ./internal/emu/installerx
```

纯规则测试跨平台可直接运行；客体脚本测试（`*_sh_test.go`）在 Linux 上跑，Windows 上跳过。Windows 集成测试留在根包 `internal/emu`。