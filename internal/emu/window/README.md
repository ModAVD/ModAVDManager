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

### Windows 老板键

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

### macOS Next v1 回放

[离线样例与摘要清单](testdata/protocol/v1/)逐字节取自 [Core 的窗口契约](https://github.com/ModAVD/ModAVD/tree/9d77404da6c85aac025ef840b5484664e48a317a/tests/contracts/window/v1)。[跨包回放测试](../../macos/window_replay_darwin_test.go)固定清单的 SHA-256，再按清单中的 `fixture_sha256` 验证回放文件。原始 proto 和描述符摘要随清单固定，由 Core 对照实际文件验证。Manager 只读取 JSON，不生成 gRPC 代码。升级时先从评审过的 Core 提交用 `git show <commit>:tests/contracts/window/v1/<file>` 分别导出两份文件，逐字节比较并复核两个协议摘要和预期，再一起更新这里的链接、测试里的提交和清单摘要。

| 事件 | Manager v1 的预期 |
| --- | --- |
| 控制客户端断开 | 测试对端完成 Unix 套接字握手，送出包长后断开。实际回执读取返回控制错误。Manager 用原授权再次查询，确认仍有效后激活一次，不重新挂接 |
| 旧窗口输入或关闭 | 分别测试新会话的成功回执与旧请求不匹配、原请求收到 `Rejected / stale_session` 两种情况。旧授权不能重新激活，关闭操作直接发送 `Detach`。公开错误为 `launch_failed`，原因是 `stale_session`。根包另测迟到的清理不能删除替换后的窗口记录 |
| 1,999 / 2,000 毫秒无首帧 | Manager 不持有首帧计时器。用假时钟让 `DisplayGrant.Run` 跨过两个时点，验证它仍在轮询，收到 `Active` 后在操作截止前恢复原授权 |
| 客体重新启动 | 即使 QEMU 身份未变，原窗口记录也不能沿用 |
| v1 回执 | 只在握手阶段接受质询。拒绝回执的 `error` 是只含小写字母、数字或下划线的非空枚举码。未知状态、字段冲突和非法编码使控制失败 |

```sh
CGO_ENABLED=1 go test -count=1 ./internal/macos ./internal/emu/window ./internal/emu -run 'TestWindowV1|TestW1|TestW2'
```

此处覆盖引擎构建 `17204250` 与窗口协议 1 的控制行为。画面、投影、触点和真实首帧计时留给 Core 的原生回放。当前与上一版窗口、Manager 的实机交叉兼容性仍需单独验证。
