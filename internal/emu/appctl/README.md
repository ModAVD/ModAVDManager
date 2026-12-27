# 客体应用安装与启动

负责向运行中的实例安装本地 APK（含客体安装锁与通道选择），以及解析目标包名/Activity 并启动客体应用。

## 入口与文件

- [install.go](install.go)：`InstallService.Install` 校验本地 APK 路径、持客体安装锁并解析安装结果。，`InstallMT` 仅供新建事务复用该安装服务，另校验本机 MT 管理器包名并确认实例中安装成功
- [launch.go](launch.go)：`AppTarget` 解析与校验启动目标；`LaunchService.OpenApp` / `LaunchApp` 启动客体应用并确认前台状态。

## 边界

- 不负责创建、删除或启动模拟器本身；实例运行状态检查与生命周期锁由根包 [facades.go](../facades.go) 和 [start.go](../start.go) 负责。

## 验证

```bash
go test ./internal/emu/appctl
```

跨平台可直接运行。
