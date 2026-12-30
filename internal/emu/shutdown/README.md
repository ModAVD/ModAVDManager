# 关机执行顺序与时间预算

负责关机事务的完整状态机：固定目标进程、处理开机与关机交叠、按预算尝试正常关机并在必要时回退到强制终止，最后发布停机回执。

## 入口与文件

- [transaction.go](transaction.go)：在调用方持有关机/重启锁后，等待并固定目标进程、校验身份条件、发布停机回执并收尾（无法核实的目标不执行关机）。
- [sequence.go](sequence.go) / [policy.go](policy.go)：`Policy.Run` 决定正常关机或强杀回退，`Policy.Graceful` 检查客体是否已开始关机，`RunLaunching` 处理尚在启动中的进程；`policy.go` 定义时间预算与重试默认值。
- [next.go](next.go) 的 `DrainNext` 在同步数据前后核对 macOS Next 的客体身份，提交关机记录后再发送 `emu kill`。这条路径不回退到强制终止。
- `Ops.Direct` 是不经 adb 的客体通道（[internal/guestctl](../../guestctl)）。有它时保存和关机先走它，私有 adb 不可用也不再直接断电；它没有应答时照旧走 adb。
- [launch.go](launch.go)：开机与关机交叠时，等待进程登记并区分刚启动与已运行的进程。

## 边界

- 不查找实例目录、不获取生命周期锁、不直接调用 ADB 或杀进程；根包 [stop.go](../stop.go) 选定目标并持锁，[stop_backend.go](../stop_backend.go) 传入该目标的实际操作回调。macOS Next 的会话绑定、窗口撤销和退出后释放租约由 [next_lease.go](../next_lease.go) 负责。

## 验证

```bash
go test ./internal/emu/shutdown
```

跨平台可直接运行，使用模拟回调，不启动也不终止真实进程。
