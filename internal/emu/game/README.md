# 游戏会话

跟踪同一次开机中的游戏启动、窗口就绪和可选的退出等待。窗口已经绘制不代表游戏加载完成。

## 入口与文件

- [support_linux.go](support_linux.go)、[support_darwin.go](support_darwin.go)、[support_other.go](support_other.go) 按平台判断能否启动游戏会话。Linux x64 需要 X11，Apple Silicon macOS 复用本轮已核验的独立窗口配置。
- [session.go](session.go) 的 `Session.Present` 在启动应用时核对客体开机标识，确认前台后等待首个可见窗口。`WaitExit` 区分应用退出、失联、客体重启和模拟器停止。
- [probe.go](probe.go) 解析客体的进程、前台应用和窗口信息。缺少完整回执时保留未知状态。

## 边界

[Manager.Start](../start.go) 负责锁定实例的游戏启动操作、核验宿主进程，并在等待退出前释放锁。[appctl](../appctl/) 负责打开应用。游戏会话只观察退出，不关闭借用的实例。

## 验证

```sh
go test ./internal/emu/game
go test ./internal/emu -run '^TestGame'
```

跨包的启动、计数和锁释放测试在 Linux x64 上运行。
