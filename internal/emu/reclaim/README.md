# 客体空间回收

负责运行中的客体空间回收（Trim / 释放无用块）前置检查、执行流程与进度表达。

## 入口与文件

- [reclaim.go](reclaim.go)：`Service.Preflight` 检查回收条件，`Service.Run` 执行客体回收流程。
- [reclaimprogress.go](reclaimprogress.go)：汇总回收阶段与进度文案。

## 边界

- 不负责离线磁盘压缩（在 [disk](../disk/)）、实例编号分配或宿主 CPU 调度；锁与入口由根包 [facades.go](../facades.go) 绑定。

## 验证

```bash
go test ./internal/emu/reclaim
```

跨平台可直接运行。
