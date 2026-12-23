# 开机等待、后置设置与状态判定

负责单次开机的全链路状态规则：宿主进程归属与冲突识别、等待 Android 开机、开机进度换算、`.setup` 后置设置与首次初始化编排、本轮就绪判定以及实例状态投影。

## 入口与文件

- [runtimeproc.go](runtimeproc.go)：`Scan` 识别已登记实例的模拟器进程；`OtherRootInstance` 检测跨根目录端口与身份冲突。
- [wait.go](wait.go) / [attempt.go](attempt.go) / [usb.go](usb.go)：`Wait` 跟踪本轮开机直到系统就绪；`StartRounds` / `WaitPinned` 管理单轮等待与锁释放；`WaitUSB` 负责首启前 USB 稳定性有界等待。
- Windows 新引擎由管理器拉起时，[私有 ADB 设备通知](../../adb/registration.go) 只用来唤醒开机探测。登记前仍定期查询，通知中断就恢复常规轮询。仍须读到 Android 报告已开机，新建 Play 实例还要检查 USB 切换。
- [progress.go](progress.go)：`ProgressStore` 读写开机进度与历史耗时，`WaitDone` 换算进度条。
- [setup_marker.go](setup_marker.go) / [setup_lanes.go](setup_lanes.go) / [setup_initialize.go](setup_initialize.go) / [setup_complete.go](setup_complete.go) / [setup_adoption.go](setup_adoption.go)：管理 `.setup` 标记、后置步骤串并行车道、经典/Next 首次初始化顺序、接管态核对与就绪提交。
- [ready.go](ready.go) / [ready_tracker.go](ready_tracker.go)：`ReadyStore` / `Tracker` 综合进程身份、客体 `boot_id`、心跳与截止时间判定本轮是否在线可用。
- [status.go](status.go)：`Project` 将单次实例观测投影为在线、开机中、正在新建、正在关机等统一状态。

## 边界

- 不直接拉起或终止进程，不自行获取实例启动锁；具体锁管理、进程启动和客体操作回调由根包 [start.go](../start.go)、[boot_wait.go](../boot_wait.go)、[boot_state.go](../boot_state.go)、[status.go](../status.go) 和 [afterboot.go](../afterboot.go) 绑定。

## 验证

```bash
go test ./internal/emu/boot
```

包含 Windows 专属测试（`*_windows_test.go`），完整验证需在 Windows 运行。
