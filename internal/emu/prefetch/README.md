# 实例数据预读

负责启动阶段在宿主侧顺序预读实例数据盘，以及在客体侧配置启动预读守护进程，缩短冷启动和加载耗时。

## 入口与文件

- [dataprefetch.go](dataprefetch.go) / [dataprefetch_windows.go](dataprefetch_windows.go) / [dataprefetch_other.go](dataprefetch_other.go)：`StartDataPrefetch` 与平台相关的宿主顺序预读 I/O。
- [prefetch.go](prefetch.go)：`SetupLaunchPrefetch` 负责客体侧启动预读守护进程的部署与开关。

## 边界

- 只读预热数据，不修改实例镜像，不负责磁盘回收或启动锁；调用时机由根包 [start.go](../start.go) 和 [facades.go](../facades.go) 决定。

## 验证

```bash
go test ./internal/emu/prefetch
```

包含 Windows 专属测试（[dataprefetch_windows_test.go](dataprefetch_windows_test.go)），完整验证需在 Windows 运行。
