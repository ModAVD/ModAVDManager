# 开机等待、后置设置与状态判定

负责单次开机的全链路状态规则：宿主进程归属与冲突识别、等待 Android 开机、开机进度换算、`.setup` 后置设置与首次初始化编排、本轮就绪判定以及实例状态投影。

## 入口与文件

- [runtimeproc.go](runtimeproc.go)：`Scan` 按根目录读取各实例的启动方式，并核对模拟器进程归属。Windows 先按名称筛选候选进程，再查创建时间。`OtherRootInstance` 检测跨根目录端口与身份冲突。
- [next_lease.go](next_lease.go) 管理 macOS Next 的启动租约。启动前登记本轮标识，随后核对启动器、QEMU 和客体身份。进程、注册记录、端口和运行锁都释放后，持有关机锁的一方才可清理旧租约。
- [wait.go](wait.go) / [attempt.go](attempt.go) / [usb.go](usb.go)：`Wait` 跟踪本轮开机直到系统就绪；`StartRounds` / `WaitPinned` 管理单轮等待与锁释放；`WaitUSB` 负责首启前 USB 稳定性有界等待。
- [count.go](count.go) 根据本轮结果和实例元数据生成开机计数所需的字段。是否计入本次启动由 [boot_state.go](../boot_state.go) 判断。
- [registration_windows.go](registration_windows.go) 和 [registration_posix.go](registration_posix.go) 选择是否使用登记通知。Windows 新引擎由管理器拉起时，[私有 ADB 设备通知](../../adb/registration.go) 唤醒开机探测。登记前仍定期查询，通知中断就恢复常规轮询。看到本轮设备开始授权或上线后，若再过一轮探测仍未应答，且私有服务确认设备已从列表消失，管理器会核对进程和端口归属，最多补发一次登记。在首次 ADB 应答之前，如果本轮运行日志中已出现引擎的完整开机完成报告，且之后两个轮询周期还未应答，也可检查一次相同的补发登记条件。引擎报告先触发检查但未进入发送请求时，仍保留之后的原有通知机会；原有通知先已完成检查则不因引擎报告再查。两条触发路径共用一次实际发送尝试，即使发送结果未知也不再次发送。只读取实际拉起前日志位置之后的新完整记录；日志换文件、截断或进程身份变化即不采用。设备仍在列表时不主动断开。仍须读到 Android 报告已开机，新建 Play 实例还要检查 USB 切换。
- Windows 开机等待和状态刷新共用 [BootStatus](../../adb/boot_status.go)，优先通过私有 ADB 的 shell-v2 读取开机属性。新拉起时，私有服务明确报告目标设备尚未登记或离线，就按未应答继续等待。其他异常仍回退到原命令。接管已有进程时保留设备重新登记。检查授权时单独查询当前设备状态，仅当私有服务明确答复该实例尚未登记时省去一次 get-state 进程；离线、授权问题和异常应答仍由原命令确认。
- Windows 新引擎冷启动后，管理器通过[私有 ADB 的 shell-v2](../../adb/setup_shell.go)读取本次开机标识并执行客体设置。只在命令发出前或服务明确拒绝时回退到 adb.exe，沿用本次命令的剩余时间。已初始化的 Play 实例启用 KernelSU 时，确认本轮无需重启、完成屏幕方向等配置后，管理器并行准备日志采集和检查宿主输入法。提前采集未取得路径时，收尾阶段再核查一次采集状态。启用 Wi-Fi 时同时处理网络设置，完成后再做联网检测。所有任务返回后才报告就绪。
- Windows 新引擎冷启动时，[开机等待](../boot_wait.go) 在补发登记、首次应答或等待结束时，取最早发生的时机写一条 `phase=adb-transport observed`。只汇总现有设备列表和探测中明确的目标状态，`track_last` 单列最后一次有效列表的结果。跟踪连接、握手、读帧或格式出错时单列 `track_interrupted=true`，保留上次有效状态。主动取消不算中断。异步跟踪不直接写计时日志。
- [packaged_report.go](packaged_report.go)：从本次启动前记录的日志位置增量识别新引擎的完整开机报告，只作 ADB 补登记提示。
- [guest_state.go](guest_state.go)：adb 没有应答时实例的状态从哪里来。`GuestStates.Ask` 先看本轮引擎日志有没有报告开机完成，再向客体的控制程序（[guestctl](../../guestctl)）问一次。答复保留 5 秒，同一进程里处理同一根目录的各个 `Manager` 共用（`GuestStatesOf`），别的进程各问各的。之后偶尔没有应答时沿用上次的答复，最多 15 秒；一直没有应答，或旧版本启动的客体没说是否在关机，就当作不知道，隔 5 秒到 1 分钟再问。[状态查询](../status.go)和 `Wait` 的 `AndroidUp` 都用它：安卓已开机而 adb 一直没有应答时，新引擎的开机等待在 30 秒后结束，不等满开机时限。加密的实例和没有控制通道的实例不走这条。
- [progress.go](progress.go)：`ProgressStore` 读写开机进度与历史耗时，`WaitDone` 换算进度条。
- [setup_marker.go](setup_marker.go) / [setup_lanes.go](setup_lanes.go) / [setup_initialize.go](setup_initialize.go) / [setup_complete.go](setup_complete.go) / [setup_adoption.go](setup_adoption.go)：管理 `.setup` 标记、后置步骤串并行车道、经典/Next 首次初始化顺序、接管态核对与就绪提交。Windows 新建带 KernelSU 的新引擎 Play 实例时，确认本轮无需重启并完成 Wi-Fi 设置后，同时关蓝牙和处理默认流量提醒。两步返回后才继续，关蓝牙失败仍记入初始化错误。
- [ready.go](ready.go) / [ready_tracker.go](ready_tracker.go)：`ReadyStore` / `Tracker` 综合进程身份、客体 `boot_id`、心跳与截止时间判定本轮是否在线可用。
- [status.go](status.go)：`Project` 将单次实例观测投影为在线、开机中、正在新建、正在关机等统一状态。

## 边界

- 不直接拉起或终止进程，不自行获取实例启动锁；具体锁管理、进程启动和客体操作回调由根包 [start.go](../start.go)、[boot_wait.go](../boot_wait.go)、[boot_state.go](../boot_state.go)、[status.go](../status.go)、[afterboot.go](../afterboot.go) 和 [next_lease.go](../next_lease.go) 绑定。

## 验证

```bash
go test ./internal/emu/boot
```

Windows 专属测试和 macOS ARM64 启动租约测试需在各自平台运行，后者还需启用 cgo。
