# 在 macOS 和 Linux 启动游戏

**简体中文** | [English](posix-game-sessions.en.md)

准备一台已安装游戏的实例。在实例卡片的「更多」里选「启动游戏…」，从列表选择应用，也可以填写包名或指定 Activity。关机时看到的是上次保存的名单。每次启动都会重新核对安装状态。

```sh
modavd play 3 com.example.game
modavd play 3 com.example.game/.Main --wait --json
```

示例里的 3 是实例编号。换成自己的编号和包名。只给包名时使用桌面入口，游戏已经在前台就直接观察。需要先开机时，`--timeout` 控制开机超时。加 `--wait` 的命令会在观察结束后返回。观察期间按 Ctrl+C 只取消观察，游戏和模拟器继续运行。

| 宿主与引擎 | 窗口行为 |
| --- | --- |
| Apple Silicon macOS，Classic | 已有窗口由 AppKit 尝试激活，系统拒绝时提示手动切回。已最小化的窗口可能仍需从程序坞恢复。新开窗口时，支持窗口锁的核心可以推迟首次显示。旧核心照常显示。 |
| Linux x86_64，Next | 沿用独立的 Fishtank 窗口和已有的启动、连接流程。需要图形会话和窗口组件。 |

只在可用的图形环境里提供菜单入口。已有实例的窗口模式冲突由原开机流程处理。启动失败不会自动关机或清理实例数据。

## 从入口到窗口

1. [命令行](../internal/cli/commands.go) 和 [游戏选择器](../internal/ui/web/js/play.js) 共用 `Manager.Start`。入口先校验包名和 Activity，按实例串行启动游戏。普通 `start`、`start --launch`、`launch` 保留原有接口。
2. [开机流程](../internal/emu/start.go) 负责创建或接管进程、执行桥、系统设置和私有 ADB。游戏会话记录最终的 QEMU 进程号、创建时间和 Android `boot_id`。无法确认身份时停止发出启动命令。
3. [会话适配器](../internal/emu/game_posix.go) 调用 [appctl](../internal/emu/appctl/launch.go) 打开应用。每条启动命令在同一个客体 shell 内核对开机身份。应用到前台后最多再观察 5 秒，要求同一个应用窗口属于目标包、可见、在屏幕上且已绘制。系统启动画面不计入。
4. 释放窗口和启动锁。只有命令行的 `--wait` 会继续观察，每次探测间隔约 2 秒。目标包离开前台且主进程连续消失 12 秒才判定退出。登录页切换、无法解析的输出和长采样空档会中断这段计时。持续 30 秒无法取得有效样本会结束观察并报告失联。休眠造成的长采样空档也会重置失联计时。

## 目录和依赖

| 位置 | 在这里处理 | 留给其他层 |
| --- | --- | --- |
| [internal/posix](../internal/posix) | 文件身份、有限读取、文件锁、可用磁盘空间、一次性窗口锁 | 不引入 ADB、引擎或 UI |
| [internal/emu/game](../internal/emu/game) | 会话状态、Android 窗口证据和退出判定 | 由调用方注入进程存活检查和 shell，不接管进程 |
| [internal/macos](../internal/macos) | AppKit、libproc、HVF、Metal、钥匙串与 macOS 文件系统行为 | 不自行选择游戏或判断游戏退出 |
| [internal/linux](../internal/linux) | Linux 进程身份、监听端口和启动时钟 | Fishtank 生命周期在 [emu/window](../internal/emu/window) |
| [internal/host](../internal/host) | 保留现有宿主接口，按构建目标选择实现 | 文件能力委托给 POSIX 或 Windows 实现 |
| [internal/emu](../internal/emu) | 连接实例、引擎、应用和会话。只在新开有窗口的 Classic 进程上带入本次锁 | 不依赖 AppKit 的具体类型 |
| [internal/ui/packages.go](../internal/ui/packages.go) | 游戏和按应用代理共用的客体名单和最近快照，保留原存储键 | 界面可以选包，最终校验在启动端 |

[配套核心补丁](https://github.com/ModAVD/ModAVD/pull/774) 通过 `MODAVD_GAME_WINDOW_GATE` 接收一次性空文件的路径。管理器持有独占锁，核心通过已打开的文件描述符检查归属和模式。核心在创建工作线程前清理环境变量。Qt 每 100 毫秒检查一次锁，从首次请求显示开始最多等 30 秒。若 Android 桌面已请求显示而游戏在 30 秒后才启动，仍可能先看到桌面。无法创建锁、管理器退出或应用启动失败时恢复原显示流程。

## 结果与后续边界

- 先看 `data.app.ok`。应用启动失败时沿用 `start --launch` 的错误和退出码。成功时，`data.game.window` 为 `drawn`、`timeout` 或 `unavailable`。只有 `drawn` 表示看到了目标窗口已绘制的证据。游戏资源可能还在加载。
- `data.game.end` 为空时未观察到结束事件。其余值为 `exited`、`stopped`、`rebooted`、`disconnected` 或 `canceled`。`data.game.interrupted` 为 `true` 表示启动或等待窗口时被中断，此时 `stopped` 和 `rebooted` 返回 7。在随后 `--wait` 观察期间，这两个事件正常结束观察，返回 0。失联返回 6，取消返回 8。
- `data.game.activation_failed` 为 `true` 时，宿主拒绝了窗口激活请求。即使无法取得绘制证据，复用已有实例也会请求一次激活。管理器不会为此申请辅助功能权限。
- 后续若给 Fishtank 增加延迟显示，应在独立窗口进程里接入，保持 QEMU 无头启动。若其他模块也要读客体名单，可以将查询与快照读写从 HTTP 处理器分离，继续使用当前元数据键。进程身份、时钟和桌面激活仍由各平台实现。
- 在 Apple Silicon 的图形会话里运行 `MODAVD_TEST_GAME_WINDOW=1 go test -count=1 -run TestActivateGameWindowFromWorker ./internal/macos`，可让工作线程请求激活独立测试进程的隐藏窗口。测试核对进程身份和窗口恢复显示，分别记录系统是否接受激活及窗口是否取得焦点。
- 上机回归应分别检查冷启动、运行中切回、未安装、系统登录页、客体重启、管理器异常退出和普通开机。单元测试无法覆盖真实桌面的焦点策略、图形加速或游戏加载。
