# 实例守护与资源监视

负责开机过程的状态采样与守护、宿主系统资源压力判定，以及客体侧资源文件监视守护进程的启停。

## 入口与文件

- [bootwatch.go](bootwatch.go) / [bootwatch_pressure.go](bootwatch_pressure.go)：`StartBootWatch` 启动开机守护并持续采样；Windows 新引擎用 `--overlay-only`，负责遮罩恢复、智能内存和宿主占用记录。Linux 新引擎使用常规守护。两者都在实例守护锁内执行[单 CCD 虚拟核调度](../hostsched/README.md)；`bootwatch_pressure.go` 判定内存等压力状态。Windows 上等待模拟器进程退出或守护取消，无法使用系统等待时沿用定时检查。
- Windows 新引擎冷启动时，`GuestBoot` 通过私有 ADB 读取当前内核的开机标识。日常被动探测继续使用不重新登记设备的查询。
- [smart_memory.go](smart_memory.go) 按客体开机标识调度 Windows Next 的智能内存优化。[next_idle_reclaim.go](next_idle_reclaim.go) 采集客体缓存和 I/O 数据，供周期回收前判断空闲状态。
- [hostwatch_windows.go](hostwatch_windows.go) / [hostwatch_other.go](hostwatch_other.go)：按平台采集宿主资源指标。
- [reswatch.go](reswatch.go)：`Service.SetupResWatch` 按配置启停客体内的资源文件监视守护进程（Windows）。

## 边界

- 只做监视与辅助守护，不拥有创建或启动事务，不向上依赖 `Manager`。
- [根包接线](../smart_memory.go) 负责检查用户开关和进程身份，在窗口锁内确认前后台状态，并执行 ADB 命令和宿主工作集裁剪。

## 验证

```bash
go test ./internal/emu/watch
```

包含 Windows 专属测试（[hostwatch_windows_test.go](hostwatch_windows_test.go)），完整验证需在 Windows 运行。
