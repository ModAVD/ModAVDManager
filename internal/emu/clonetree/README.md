# 实例文件树克隆

负责计算实例目录的克隆计划（保留、改写或拍平磁盘后备链，估算所需空间）并执行文件树复制。

## 入口与文件

- [plan.go](plan.go)：`Copier.Plan` 遍历源实例目录，生成复制与后备链处理计划。
- [copy.go](copy.go)：`Copier.Copy` 按计划执行复制，普通文件持久化复用 `disk.CopyFileSync`。
- [sparse_windows.go](sparse_windows.go) / [sparse_other.go](sparse_other.go)：按平台处理稀疏文件复制。Windows 在查询已分配区间前先将源文件刷盘，避免漏掉刚写入的数据。刷盘失败时停止复制。

## 边界

- 不分配新实例编号，也不写入实例元数据；实例锁、注册和失败回滚由根包 [clone.go](../clone.go) 负责。

## 验证

```bash
go test ./internal/emu/clonetree
```

跨平台可直接运行。
