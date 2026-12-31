# 游戏导入

负责将本机实例、其他模拟器或通过本机 ADB 端口连接的安卓设备中的游戏安装包与数据目录导入到目标 ModAVD 实例，包含来源校验、实例状态检查、传输执行与预计耗时估算。

## 入口与文件

- [service.go](service.go) / [game_import.go](game_import.go)：`Service.ImportGames` 入口与核心导入编排。
- [game_import_instance.go](game_import_instance.go) / [game_import_instance_flow.go](game_import_instance_flow.go) / [game_import_boot.go](game_import_boot.go)：来源与目标实例状态校验、受限应用检查和必要的启动准备。
- [offline_source.go](offline_source.go) / [package_settings.go](package_settings.go)：只读浏览已关机的 MuMu 和雷电，按安卓主用户的应用列表读取安装包和公开资源。磁盘解析见 [vendorfs](../../gamesource/vendorfs/)。
- [browse_apps.go](browse_apps.go)：仅在请求名称时读取应用名。离线时从 `base.apk` [解析应用名](../../apk/label.go)，在线时向来源查询。读不到名称时仍保留该应用。
- 目标端沿用 ADB 传输、临时目录校验和安卓安装流程。
- [adb_source.go](adb_source.go)：Windows 本机 ADB 直连、启动标识校验与安装包及公开目录检查。
- [game_import_device.go](game_import_device.go) / [game_import_transfer.go](game_import_transfer.go) / [game_import_restricted.go](game_import_restricted.go)：客体设备操作、数据分阶段传输与受限包处理。
- [import_eta.go](import_eta.go) / [import_measure.go](import_measure.go)：导入速度测量与预计剩余时间估算。

## 边界

- 不负责通用单 APK 安装（在 [appctl](../appctl/)）或整机克隆（在 [clonetree](../clonetree/)）。

## 验证

```bash
go test ./internal/emu/gameimport
```

包含 Windows 专属测试（`*_windows_test.go`），完整验证需在 Windows 运行。
