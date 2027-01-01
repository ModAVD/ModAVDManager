# 根包文件索引

先在[功能包索引](README.md#功能包索引)找实现。下表列出 `emu` 根包的入口、持锁范围和跨包调用。增删或移动根包 Go 文件时同步更新本页。

| 要改的职责 | 根包入口 | 根包保留的工作 |
| --- | --- | --- |
| Manager 和对外结果 | [manager.go](manager.go)、[types.go](types.go)、[engine.go](engine.go) | 绑定根目录与 ADB、核对引擎能力，维持 CLI、UI 和 MCP 使用的类型与方法 |
| 操作锁和错误状态 | [operation_locks.go](operation_locks.go)、[error_details.go](error_details.go) | 共享实例锁和管理器端口锁，给错误附上观察到的状态 |
| 启动、接管和游戏会话 | [start.go](start.go)、[process_lifecycle.go](process_lifecycle.go) | 选择进程、持启动锁、协调取消与重启。[game](game/) 确认窗口就绪后释放游戏启动锁，再按需等待退出 |
| 进度、就绪和状态 | [boot_state.go](boot_state.go)、[boot_wait.go](boot_wait.go)、[start_progress.go](start_progress.go)、[status.go](status.go) | 将同一轮的进程、开机标识、ADB 通知和进度交给 [boot](boot/)，汇总状态与计数 |
| 宿主启动与镜像 | [launch.go](launch.go) | 在修改启动标记前调用 [disk](disk/) 核对后备镜像，固定本次 Next 启动的 SDK 和端口，交给 [hostlaunch](hostlaunch/) 准备参数、环境和系统镜像 |
| 客体程序的开机后工作 | [guestwork.go](guestwork.go) | 决定这次启动把哪些脚本交给客体程序（[guestctl](../guestctl/) 的 WorkPlan），开机后读一次结果；没有应答或它没接的部分仍由 [afterboot_lanes.go](afterboot_lanes.go) 经 adb 启动 |
| 窗口与旋转 | [window.go](window.go)、[window_orientation.go](window_orientation.go) | 核验窗口归属，绑定标题栏旋转回调。窗口进程、关窗事件、排列与老板键在 [window](window/) |
| macOS Next 生命周期 | [next_lease.go](next_lease.go)、[display_darwin.go](display_darwin.go)、[display_other.go](display_other.go) | 按同一实例和进程绑定 ADB 会话、窗口和启停锁。租约在 [boot](boot/next_lease.go)，同步关机在 [shutdown](shutdown/next.go)，窗口授权在 [window](window/display_darwin.go) |
| 创建、复制与归档 | [crud.go](crud.go)、[create_reservation.go](create_reservation.go)、[createinit.go](createinit.go)、[clone.go](clone.go)、[instance_archive.go](instance_archive.go) | 在锁内安排首次启停、注册和回滚，批量创建先占住编号。创建事务在 [provision](provision/)，复制计划在 [clonetree](clonetree/)，共享对象和块索引在 [sharedisk](sharedisk/)，单实例归档和还原在 [instancearchive](instancearchive/) |
| 删除与设置 | [instance_delete.go](instance_delete.go)、[instance_update.go](instance_update.go) | 确认允许删除的文件范围，校验并提交配置，提供机型选项。模块可用性及转译层选择在 [ksu](ksu/) |
| 关机 | [stop.go](stop.go)、[stop_instance.go](stop_instance.go)、[stop_backend.go](stop_backend.go) | 持锁核验目标、绑定 ADB 和进程操作。[shutdown](shutdown/) 决定顺序、回执和回退 |
| 执行桥及恢复 | [bridge.go](bridge.go)、[bridge_recovery.go](bridge_recovery.go)、[bridge_update.go](bridge_update.go)、[bridgeboot.go](bridgeboot.go)、[bridge_next_control.go](bridge_next_control.go) | 保持原实例的事务锁，协调跨重启互斥、恢复和客体操作。经典执行桥在 [bridge](bridge/)，Next 列表规则在 [nextbridge](nextbridge/) |
| 客体设置与维护 | [afterboot.go](afterboot.go)、[afterboot_next.go](afterboot_next.go)、[afterboot_lanes.go](afterboot_lanes.go)、[guestbake.go](guestbake.go)、[guestfix.go](guestfix.go) | 绑定本轮设置、补丁与重启时机。首启顺序在 [boot](boot/)，客体设置在 [guesttune](guesttune/)，库补丁在 [guestfix](guestfix/) |
| 智能内存优化 | [smart_memory.go](smart_memory.go) | 核实进程身份和窗口前后台，执行 ADB 与宿主工作集操作。调度、空闲判定和回收策略在 [watch](watch/) |
| 按实例选择宿主机显卡 | [host_gpu.go](host_gpu.go) | 校验并保存实例的显卡键，把当前枚举匹配成模拟器的 Vulkan 设备序号；枚举与进程内缓存在 host、precheck |
| 私有 ADB | [adbcmd.go](adbcmd.go) | 私有服务器直连、`modavd adb` 透传与[前台图层采样](layerfps/README.md)的实例入口。客户端在 [internal/adb](../adb/)，应用操作在 [appctl](appctl/) |
| 功能包接线 | [facades.go](facades.go)、[facades_windows.go](facades_windows.go) | 组装服务、传入所需回调并维持现有公开入口 |

## 哪些测试留在根包

单包能复现的测试跟实现走。需要真实 Manager、多个服务、操作锁或平台后端的测试按职责和编译条件归组。文件名后缀和 `//go:build` 都会影响哪些平台运行测试。

| 范围 | 集成测试 |
| --- | --- |
| 跨平台 | [core_logic_test.go](core_logic_test.go)、[bridge_logic_test.go](bridge_logic_test.go)、[guest_logic_test.go](guest_logic_test.go)、[next_logic_test.go](next_logic_test.go)、[next_wifi_test.go](next_wifi_test.go)、[host_gpu_test.go](host_gpu_test.go)、[next_host_composer_test.go](next_host_composer_test.go) |
| Windows 核心与生命周期 | [core_windows_test.go](core_windows_test.go)、[flow_windows_test.go](flow_windows_test.go)、[guestwork_windows_test.go](guestwork_windows_test.go)、[next_windows_test.go](next_windows_test.go) |
| Windows 专项 | [guest_windows_test.go](guest_windows_test.go)、[disk_windows_test.go](disk_windows_test.go)、[storage_windows_test.go](storage_windows_test.go)、[bridge_next_windows_test.go](bridge_next_windows_test.go)、[translator_windows_test.go](translator_windows_test.go)、[installer_next_windows_test.go](installer_next_windows_test.go)、[refresh_afterboot_windows_test.go](refresh_afterboot_windows_test.go)、[app_root_noroot_windows_test.go](app_root_noroot_windows_test.go)、[app_icons_windows_test.go](app_icons_windows_test.go) |
| Windows 外部测试包 | [create_report_windows_test.go](create_report_windows_test.go) |
| Windows 创建、复制与归档 | [create_reservation_windows_test.go](create_reservation_windows_test.go)、[create_copy_collision_windows_test.go](create_copy_collision_windows_test.go)、[instance_archive_windows_test.go](instance_archive_windows_test.go)、[archive_export_mode_windows_test.go](archive_export_mode_windows_test.go) |
| 非 Windows | [gates_other_test.go](gates_other_test.go)、[stock_host_test.go](stock_host_test.go)、[testmain_other_test.go](testmain_other_test.go)、[stock_afterboot_test.go](stock_afterboot_test.go) |
| Linux，Linux x64 的窗口和游戏会话 | [linux_only_test.go](linux_only_test.go)、[window_linux_test.go](window_linux_test.go)、[game_linux_test.go](game_linux_test.go) |
| Apple Silicon macOS，启用 cgo | [next_darwin_test.go](next_darwin_test.go) |
| macOS | [create_reservation_darwin_test.go](create_reservation_darwin_test.go) |
