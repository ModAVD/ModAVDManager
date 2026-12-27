# 创建事务与实例编号

负责新建实例时的编号分配、创建状态与取消标记、初始化事务编排，以及新建进度和耗时估算。

## 入口与文件

- [allocate.go](allocate.go) / [files.go](files.go)：`Allocator` 分配可用实例编号并检查资源；`files.go` 判断残留文件是否占号。
- [state.go](state.go) / [cancel.go](cancel.go)：`Attempt.State` / `Set` 读写创建状态；`Begin` / `Finish` 与外部取消共享 `stop` 锁。
- [setup.go](setup.go)：管理一次新建初始化事务（可见占用 → 观察取消 → 开机核验 → 单独预算关机 → 发布可用）。 可选的 MT 管理器预装在开机和初始化核验完成后、关机前执行；失败或取消按原新建恢复路径保留预装选项，不保存 APK 路径。
- [progress.go](progress.go) / [timing.go](timing.go)：`Plan` / `NextPlan` 定义经典与 Next 引擎的新建阶段；`NewProgress` / `NewTiming` 换算进度与预计耗时。
- [progress_store.go](progress_store.go) / [progress_trace.go](progress_trace.go)：持久化进度与 ETA 供状态页读取，并生成阶段诊断轨迹。

## 边界

- 不直接执行客体初始化、执行桥安装或真实开机/关机；跨模块编排与创建锁由根包 [crud.go](../crud.go) 和 [createinit.go](../createinit.go) 绑定回调传入。

## 验证

```bash
go test ./internal/emu/provision
```

纯单测使用临时目录和模拟流程，跨平台可直接运行，不依赖真实安卓镜像。
