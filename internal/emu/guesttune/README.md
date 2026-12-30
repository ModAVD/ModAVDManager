# 开机后客体设置

负责开机后对 Android 客体系统执行的各类调优与设置：应用保活、联网检测、静默通知与通知音、Vulkan/GLES 渲染模式、屏幕方向、预装应用停用，以及 GLES 3.2 图形能力开关。

## 入口与文件

- [service.go](service.go)：`Service` 汇总并连接各项开机后客体设置能力。
- [install_sources.go](install_sources.go) 保存两代引擎共用的安装来源脚本。脚本行为由[独立测试](install_sources_test.go)验证，调用时机与日志在 [afterboot.go](../afterboot.go)。
- [app_keepalive.go](app_keepalive.go) / [captive_portal.go](captive_portal.go) / [quietnotifs.go](quietnotifs.go) / [notifysound.go](notifysound.go)：应用保活、联网门户检测、通知静默与默认通知音关闭。
- [wifi.go](wifi.go)：新引擎实例存好 Wi-Fi 网络，之后由安卓自动连接。
- [uwb.go](uwb.go)：Windows 新引擎的 Google Play 实例默认关闭 UWB，在后续开机时确认安卓已经保存设置，之后保留用户的选择。
- [dataalerts/DataAlerts.java](dataalerts/DataAlerts.java)：新引擎关闭系统默认流量提醒和上限。`quietnotifs.go` 嵌入编好的 DEX，日常编译不需要 Android SDK。
- [vkmode.go](vkmode.go) / [renderer.go](renderer.go) / [gles32.go](gles32.go)：Vulkan 模式、GLES/软件渲染检测及记录过期判定，以及 `GLES32Service` 客体 GLES 3.2 能力检查与切换。
- [refresh.go](refresh.go) / [refresh_mode.go](refresh_mode.go) / [refresh_record.go](refresh_record.go)：按实例刷新率同步 Android 最低和最高刷新率，高刷时关闭内容帧率匹配。Linux Next 在同一个客体备份中记录原值、写入值和未完成写入的目标。当前值与记录不符时保留客体设置。写入前复核失败时仅撤回本次未生效的记录，首次写入已开始时保留中断恢复能力。旧备份只有原值，首次迁移还接受旧版写入的相同高刷值，见 [Linux 说明](../../../docs/zh/linux.md)。
- [orientation.go](orientation.go) / [runtime.go](runtime.go) / [preinstalled.go](preinstalled.go)：屏幕方向与运行中画布调整、客体回写/气球/忙等预算、两代引擎预装应用停用清单。Windows 新引擎首次启动带 KernelSU 的 Play 镜像时，[开机流程](../afterboot_next.go)在确认这次开机不重启后，先读取一次包列表，用网络设置和关蓝牙的时间抵扣两次读取之间的等待。网络等准备工作超过两个采样间隔时重新取样。仍须关蓝牙后复查两次读到的列表一致、满足完整性条件，才会停用应用。

## 边界

- 不决定重启顺序、就绪时机或宿主 GPU 启动环境（宿主环境在 [hostlaunch](../hostlaunch/)）；用户标题栏旋转在根包 [window_orientation.go](../window_orientation.go) 核对启动身份后传入本包。

## 验证

```bash
go test ./internal/emu/guesttune
```

包含 Windows 专属测试（`*_windows_test.go`），完整验证需在 Windows 运行。
