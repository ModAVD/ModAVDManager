# 宿主启动参数与环境

负责构造经典引擎和 Next 引擎的启动命令行、进程环境变量、显示/帧率/声音配置，以及拉起进程前的最后核对。

## 入口与文件

- [args.go](args.go)：`SDKArgs` 构造经典引擎参数，`NextArgs` 构造 Windows 新引擎与 Linux Preview 参数。Linux 始终传入 `-no-window` 和 `-no-qt`，由管理器单独启动 Fishtank。
- [data_encryption.go](data_encryption.go) 按实例选择 Next 系统镜像，准备失败时终止启动。首次生成未加密数据盘所需的系统镜像副本时，按块读写和计算两份摘要，逐行识别唯一的目标条目。启动器参数由 `InsertLauncherArgs` 放在 `-qemu` 之前。
- [environment.go](environment.go) / [gpuenv_darwin.go](gpuenv_darwin.go) / [gpuenv_other.go](gpuenv_other.go) / [keymap.go](keymap.go)：组合私有 ADB、引擎数据目录、宿主 GPU 环境及窗口键位回调环境变量（`KeymapEnv`）。
  新引擎还会收到[需要隔离的本机端口](../../../docs/zh/advanced.md#adb-和端口)和管理器的端口锁目录。
- [presentation.go](presentation.go)：根据启动方式写入显示、帧率和声卡配置，并生成一致的启动参数与日志。
- [spawn.go](spawn.go)：在配置锁内检查窗口键位、准备启动目录，并在真正拉起进程前做最后一次停止核对。
- [cst.go](cst.go) / [syncio_windows_args.go](syncio_windows_args.go)：WHPX 同步磁盘参数与 `_CST` 表配置。
- [screenshots.go](screenshots.go) / [savepath_windows.go](savepath_windows.go) / [savepath_other.go](savepath_other.go)：截图与日志保存路径选择与创建。

## 边界

- 不决定启动轮次、不持有实例锁；CPU 调度策略独立在 [hostsched](../hostsched/)，遗留共享内存诊断在 [diag](../diag/)。
- 实际拉起时机、实例锁与进程归属由根包 [launch.go](../launch.go) 和 [start.go](../start.go) 控制。

## 验证

```bash
go test ./internal/emu/hostlaunch
```

包含 Windows 专属测试（`*_windows_test.go`），其中两代引擎参数的黄金测试需在 Windows 运行。
