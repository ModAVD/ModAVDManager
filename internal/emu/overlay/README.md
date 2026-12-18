# 启动覆盖窗口

负责开机过程中遮盖模拟器窗口的启动覆盖层状态机、所有权标记、异常恢复以及平台窗口定位。

## 入口与文件

- [overlay.go](overlay.go)：覆盖窗口状态机、标记文件、所有权核对与恢复规则。
- [overlay_windows.go](overlay_windows.go) / [overlay_place_windows.go](overlay_place_windows.go) / [overlay_other.go](overlay_other.go)：按平台实现覆盖窗口的创建、显示与跟随定位。

## 边界

- 不持有模拟器启动锁；普通模拟器窗口管理、排列与老板键归 [window](../window/)。

## 验证

```bash
go test ./internal/emu/overlay
```

包含 Windows 专属测试（[overlay_place_windows_test.go](overlay_place_windows_test.go)），完整验证需在 Windows 运行。
