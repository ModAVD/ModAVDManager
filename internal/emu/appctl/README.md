# 客体应用安装与启动

负责向运行中的实例安装本地 APK（含客体安装锁与通道选择），以及解析目标包名/Activity 并启动客体应用。

## 入口与文件

- [install.go](install.go)：`InstallService.Install` 校验本地 APK 路径、持客体安装锁并解析安装结果。`InstallNew` 先核对清单中的包名，再由安卓安装会话限制包名并拒绝覆盖已有应用。
- [launch.go](launch.go) 中的 `AppTarget` 解析与校验启动目标。`LaunchService.OpenApp` 和 `LaunchApp` 用一次只读查询核对安装状态、进程和前台应用。查询超时丢失安装信息时单独补查安装状态。仅给包名、前台状态未知且找不到桌面启动入口时，再查一次前台，确认应用已在前台就直接返回。指定 Activity 时跳过启动前的前台检查。启动后立即确认前台，若尚未切换，100 毫秒后再查一次，之后按原有的 500 毫秒间隔复查。Windows 新引擎通过[私有 ADB 的 shell-v2](../../adb/setup_shell.go)执行这些命令。

## 边界

- 不负责创建、删除或启动模拟器本身；实例运行状态检查与生命周期锁由根包 [facades.go](../facades.go) 和 [start.go](../start.go) 负责。

## 验证

```bash
go test ./internal/emu/appctl
```

跨平台可直接运行。
