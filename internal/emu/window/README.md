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

在 Windows 上核对多实例老板键（[ModAVD/ModAVD#997](https://github.com/ModAVD/ModAVD/issues/997)）：

```powershell
go test ./internal/emu -run '^TestToggleBossKey(Windows)?$' -count=1
go test ./internal/emu -run '^$' -bench '^BenchmarkToggleBossKeyWindows$' -benchtime=10x -count=3
go test ./internal/emu -run '^TestBossKeyTargetsWindowsIdentity$' -count=1
go test ./internal/emu -run '^$' -bench '^BenchmarkBossKeyTargetsWindows$' -benchtime=30x -count=3 -benchmem
```

老板键只对已有窗口请求隐藏或显示，不进入关闭窗口程序的「后台运行」流程。测试用独立进程模拟 Next 的窗口程序，核对切换前后的主窗口句柄和进程，其他快捷键、无窗口实例和 Qt 辅助窗口不参与切换。

基准分别运行 1、5、9 个窗口，交替隐藏和显示，等本次切换完成才开始下一次。每次按键记录以下指标，耗时单位为纳秒。

| 指标 | 测量范围 |
| --- | --- |
| `dispatch-ns/op` | 从调用 `ToggleBossKey` 到返回，包含下面两类进程查询 |
| `settled-ns/op` | 从同一起点到观察到全部主窗口的可见状态变化，包含轮询开销 |
| `qemu-scans/op`、`qemu-scan-ns/op` | 查找引擎时调用 `listQemuProcesses` 的次数和总耗时 |
| `window-finds/op`、`window-find-ns/op` | 核对窗口归属时调用 `windowProgramFind` 的次数和总耗时，Windows 上直接读取指定进程的身份，必要时回退到进程快照 |

另一个基准 `BenchmarkBossKeyTargetsWindows` 只测管理器每三秒执行的老板键轮询，不发送窗口显隐操作，同时报告内存分配。

引擎枚举结果会丢弃，只使用测试提供的引擎进程和启动参数。这里不测全局热键分发、桌面合成和客体渲染。
