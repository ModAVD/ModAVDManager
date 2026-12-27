# 模拟器窗口管理

负责新引擎独立窗口进程的生命周期管理、经典/新引擎窗口模式判定、Windows 关窗事件探测，以及普通窗口排列与老板键切换。

## 入口与文件

- [proc.go](proc.go)：`ProcService` 负责窗口进程的启动/复用（`Start`）、记录与进程核验（`Check`）、关闭检测（`Closing`）、只关窗口不关机（`Detach`）与引擎退出后的清理（`Settle`）。
- [registration_windows.go](registration_windows.go) 在外部实例启动窗口时提供与实例目录同级的登记文件。窗口程序从引擎发现记录中的 `avd.dir` 推算登记位置。上次启动中断后，管理器会重新核对实例归属和包内登记。已有同名文件必须是无重解析点、只有一个硬链接且内容完全匹配的普通文件，开窗期间只读复用并禁止改写和替换。仅本次新建的文件会在核对文件身份和内容后清理。
- [display_darwin.go](display_darwin.go) 核对 macOS Next 窗口记录与启动租约。授权时先写入记录再提交，回执丢失后向原窗口查询进度。
- [mode.go](mode.go)：`ClassicWindowed` 与 `AdoptionConflict` 判定经典引擎是否有窗口以及接管模式是否冲突。
- [closing_windows.go](closing_windows.go) / [closing_other.go](closing_other.go)：`RetainBootCloseEvent` 与 `BootWindowClosing` 探测 Windows 经典引擎 QEMU 的关窗命名事件。
- [bosskey.go](bosskey.go) / [arrange_windows.go](arrange_windows.go) / [arrange_other.go](arrange_other.go)：`ControlService` 管理老板键目标与显示切换，以及多窗口排列。每轮扫描从同一次清单读取中取出各实例的老板键，窗口状态仍实时查询。

## 边界

- 启动覆盖窗口独立在 [overlay](../overlay/)；窗口归属的引擎启动轮次和 `SetWindowVisible` / 标题栏旋转回调由根包 [window.go](../window.go) 和 [window_orientation.go](../window_orientation.go) 绑定。macOS 的 [display_darwin.go](../display_darwin.go) 负责持锁、绑定客体会话及调用窗口程序。

## 验证

```bash
go test ./internal/emu/window
```

macOS Next 授权测试需在启用 cgo 的 Apple Silicon Mac 上运行。老板键与跨引擎窗口生命周期的 Windows 集成测试留在根包 `internal/emu`。
