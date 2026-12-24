# 模拟器管理模块

`modavd/internal/emu` 是 CLI、UI 和 MCP 使用的入口。这里的 Manager 负责选定根目录和实例、取得跨进程锁、核验宿主进程，然后调用领域包。没有二级 manager 包，也不需要通过一份别名清单找实现。[根包文件索引](ROOT_FILES.md) 列出各入口仍需负责的部分。

## 从要改的行为进入

| 要改什么 | 谁负责决定 | 哪一层执行 |
| --- | --- | --- |
| 新建选哪个编号、何时取消或完成、进度怎么估算 | [provision](provision/) | [crud.go](crud.go)、[createinit.go](createinit.go) 在锁内安排第一次开机和关机 |
| 克隆时哪些镜像重写、复制需要多少空间 | [clonetree](clonetree/) 的 Plan 和 Copy | [clone.go](clone.go) 持锁，复制成功后才注册；失败则回滚 |
| 同一进程重启客体后该不该报“在线”、进度与状态展示 | [boot](boot/) | [boot_state.go](boot_state.go) 开始/结束记录，[status.go](status.go) 读取 |
| 普通关机、重试、何时退到强制终止 | [shutdown](shutdown/) 的 Execute / Policy.Run | [stop.go](stop.go) 绑定实例并持锁，[stop_backend.go](stop_backend.go) 提供针对目标进程的实际操作 |
| ADB 等待、进程归属、收养或继续未完成的设置 | [boot](boot/) | [start.go](start.go) 共享同一次启动的锁、进程身份和取消原因 |
| 宿主启动参数、开机后调优 | [hostlaunch](hostlaunch/) 和 [hostsched](hostsched/) | [afterboot.go](afterboot.go) 将宿主和 [guesttune](guesttune/) 客体步骤编排在一起 |
| 执行桥的跨重启进度、备份回写、内容核对、游戏名单 | [bridge](bridge/) | [bridge_recovery.go](bridge_recovery.go) 保持原实例的事务锁，[launch.go](launch.go) 前校验后备镜像，[afterboot.go](afterboot.go) 绑定游戏名单写入时机 |
| 客体桌面、输入法与图形渲染（含 GLES 3.2） | [guesthome](guesthome/)、[guestime](guestime/)、[guesttune](guesttune/) | [facades.go](facades.go) 绑定选定的客体操作；[boot](boot/) 决定首启步骤 |
| 客体库补丁、覆盖层烘焙、linker64 别名、直接链接与准确 SIGSEGV | [guestfix](guestfix/) | [guestfix.go](guestfix.go)、[guestbake.go](guestbake.go)、[facades.go](facades.go) 绑定本轮 ADB、锁和推送；[afterboot.go](afterboot.go) 决定何时执行 |
| 系统安装器要不要装、失败后怎么恢复 | [installerx](installerx/) | [facades.go](facades.go) 转接 Manager 调用，[bridge.go](bridge.go) 与 [start.go](start.go) 绑定锁、重启与恢复顺序 |
| KernelSU 启用、ramdisk 证明与 Next 模块 | [ksu](ksu/) | [facades.go](facades.go)、[afterboot_next.go](afterboot_next.go) 绑定本机校验、锁与试启动 |
| Next 服务配置、回执与执行桥列表 | [nextbridge](nextbridge/) | [facades.go](facades.go)、[bridge_next_control.go](bridge_next_control.go) 绑定本轮启停与状态 |
| 新引擎窗口进程、关窗事件、普通窗口排列与老板键 | [window](window/) | [window.go](window.go) 核对窗口所属的启动轮次，[facades.go](facades.go) 绑定排列与老板键 |
| 安装 APK 与启动客体应用 | [appctl](appctl/) | [facades.go](facades.go) 绑定实例状态检查与客体连接 |
| 开机读到哪份 modavd.toml | [instsettings](../instsettings/) | [launch.go](launch.go)、[facades.go](facades.go) 绑定当前实例 |

## 功能包索引（30 个）

### 创建与存储

- [provision/](provision/README.md)：创建事务、实例编号与新建进度。
- [clonetree/](clonetree/README.md)：实例文件树克隆。
- [instancearchive/](instancearchive/README.md)：已关机 Next 实例的归档格式、磁盘重建与分阶段导入。
- [disk/](disk/README.md)：实例磁盘维护、扩容与整理策略。
- [reclaim/](reclaim/README.md)：客体空间回收。
- [prefetch/](prefetch/README.md)：实例数据预读。

### 启动、关机与监控

- [boot/](boot/README.md)：宿主进程归属、开机等待、进度换算、首启与后置设置、就绪判定与状态投影。
- [hostlaunch/](hostlaunch/README.md)：经典/Next 启动参数、环境与截图路径。
- [hostsched/](hostsched/README.md)：宿主 CPU 调度计划。
- [shutdown/](shutdown/README.md)：关机目标核验、回执、顺序和时间预算。
- [watch/](watch/README.md)：实例守护与资源监视。
- [diag/](diag/README.md)：诊断与日志。
- [precheck/](precheck/README.md)：宿主与组件预检查。

### 执行桥与客体功能

- [bridge/](bridge/README.md)：经典执行桥文件清单、跨重启事务、恢复记录、离线备份、后备镜像与游戏名单。
- [nextbridge/](nextbridge/README.md)：Next 引擎服务配置、回执与执行桥列表规则。
- [guestfix/](guestfix/README.md)：客体库补丁与烘焙规则、linker64 别名、直接链接与准确 SIGSEGV。
- [guesttune/](guesttune/README.md)：开机后客体设置与 GLES 3.2 图形能力。
- [guesthome/](guesthome/README.md)：客体桌面安装、迁移和校验。
- [guestime/](guestime/README.md)：宿主输入法的客体安装与选择。
- [installerx/](installerx/README.md)：系统安装器部署、校验与恢复状态机。
- [ksu/](ksu/README.md)：KernelSU 启用、ramdisk 证明与 Next 模块。
- [appctl/](appctl/README.md)：APK 安装与启动客体应用。
- [gameimport/](gameimport/README.md)：游戏导入。
- [regional/](regional/README.md)：语言、区域和时区。
- [appproxy/](appproxy/README.md)：应用网络代理。
- [approot/](approot/README.md)：应用 root 设置。
- [playstore/](playstore/README.md)：Play 商店状态与配置。

### 窗口与共享格式

- [window/](window/README.md)：新引擎窗口进程生命周期、Windows 关窗事件、普通窗口排列与老板键。
- [overlay/](overlay/README.md)：启动覆盖窗口。
- [contract/](contract/README.md)：模块间共享的数据格式。

## 依赖与测试

- 功能包不导入 `modavd/internal/emu`，只接收实际需要的路径、已选进程、锁或小型回调。多个功能确实共用的数据协议才进入 contract。
- 在功能目录写能单独运行的测试；使用真实 Manager 拼接多个服务、验证生命周期锁和平台后端的测试留在根包。调试一个包用 `go test ./internal/emu/<包名>`，改过接线再执行 `go test ./...` 和 `go vet ./...`。
- 根包仍管理能够同时触及启动、关机和客体的公共入口与跨阶段锁；真正的等待、初始化和提交顺序在功能包。当操作跨多个功能时，传入同一实例已经选定的进程或轮次，不再引入并行的入口。
- 根包对各功能包的门面与接线集中在 [facades.go](facades.go)（平台相关部分在 [facades_windows.go](facades_windows.go)）；根包测试按领域与构建平台合并成 12 个文件，每个合并段开头注明原文件。
