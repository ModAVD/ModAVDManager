# 实例守护与资源监视

负责开机过程的状态采样与守护、宿主系统资源压力判定，以及客体侧资源文件监视守护进程的启停。

## 入口与文件

- [bootwatch.go](bootwatch.go) / [bootwatch_pressure.go](bootwatch_pressure.go)：`StartBootWatch` 启动开机守护并持续采样；新引擎用 `--overlay-only`，只做遮罩恢复、智能内存和宿主占用记录；`bootwatch_pressure.go` 判定内存等压力状态。
- [hostwatch_windows.go](hostwatch_windows.go) / [hostwatch_other.go](hostwatch_other.go)：按平台采集宿主资源指标。
- [reswatch.go](reswatch.go)：`Service.SetupResWatch` 按配置启停客体内的资源文件监视守护进程（Windows）。

## 边界

- 只做监视与辅助守护，不拥有创建或启动事务，不向上依赖 `Manager`。

## 验证

```bash
go test ./internal/emu/watch
```

包含 Windows 专属测试（[hostwatch_windows_test.go](hostwatch_windows_test.go)），完整验证需在 Windows 运行。
