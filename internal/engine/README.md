# 引擎选择策略

**简体中文** | [English](README.en.md)

宿主支持、显式新建、缺省新建和读取记录分别判断。下表列出目标策略。

| 宿主 | 可运行 | 可新建 | 省略引擎的新建请求 |
| --- | --- | --- | --- |
| Windows x64 | Classic、Next | Next | Next |
| Linux x64 | Next | Next | Next |
| macOS Apple Silicon | Next | Next | Next |

预览开关只允许显式选择标记为预览的引擎，不会把预览引擎变成默认值。Google 的包名中有 Preview，不决定 Manager 的选择策略。组件缺失时报告选中引擎缺少的文件，不回退。已有记录仍按元数据解释，缺键表示 Classic，未知值不能启动。Mac 不迁移旧数据盘，也不把缺键实例认作 Next。列出、诊断和停止已有 Next 不要求打开预览开关。

## Apple Silicon 无头基线

[N0a 实测记录](https://github.com/ModAVD/ModAVD/blob/71cecfa216a707f1c2375686101a4d5d73c19ac1/docs/macos/ModAVD-macOS-Next-Checks.md)的 A3、B1 和 B2 记录了以下边界。

- N11 使用官方 `emulators;17204250`（37.1.11）和普通 SDK 37.3.10 工具。客体为 Android 17、API 37.0、Google Play、`arm64-v8a`，由 HVF 加速。认领运行实例须确认实际后继为 `bin/qemu-system-aarch64`。
- 启动传入 `-no-window -no-snapshot -accel on -gpu host -no-metrics`，使用认证 gRPC，并设置 `ANDROID_EMU_ENABLE_CRASH_REPORTING=0`。官方启动器拒绝 `-no-qt`。未观察到 `-share-vid` 对应的命名共享内存，因此不传这两个参数。引擎仍可能访问更新或功能配置服务。
- P37 的 **8/8/7/7** 依次是目录版本、SDK Manager 安装后 XML 版本、归档内属性版本、安装后属性版本。原始 r08 ZIP 不含 `package.xml`。只接受已核验的 P37 组合，不能改写 Google 属性或对其他镜像放宽版本匹配。

[生产依赖与 AST 检查](../../scripts/archcheck/README.md)包含原生 Darwin arm64 cgo 文件检查。它与实机冷启分别验收。

## macOS 本地运行

便携测试根的 `sdk/emulator` 提供 SDK 工具，`sdk/engine-next` 提供启动器、加速检查和 QEMU。两者同级，嵌套会破坏 Google 资源签名。原生工作区由 `WithProgram` 绑定工作区外的同级程序目录，工作区的 `sdk` 只放平台工具和系统镜像。缺少引擎或 SDK 工具时按固定版本重新装配，`components fetch --engine next` 只能补齐 adb 和 P37。

`create` 在无头初始化后同步关机。`start` 默认无头，仅在[绑定独立窗口](#macos-独立窗口)后支持 `--window`。每轮启动先固定目录、程序和端口，再依次记录 `intent`、`launching`、`bound`、`ready`。私有 ADB 服务需指向同一客体，Android 和包管理器均就绪后才发布成功。超时后可再次执行 `start` 接管。原生工作区不会派生只知道根路径的开机守护，客体自行重启后须重新执行 `start`。

`stop` 复核身份并通过脚本端口执行 `sync`，重新核对开机标识，记录 `draining` 后才发送 `emu kill`。启动器、QEMU、运行记录、锁和本轮三个端口全部释放后才删除租约。私有服务可留给同工作区的其他实例。证据不足会保留占用，不支持 `--force`。不要手动删除运行锁或租约。

## macOS 独立窗口

Manager 暂未随包提供 `NextDisplay.app`。Apple Silicon 原生 cgo 构建可以自行绑定 Core 的窗口程序。将 `MODAVD_NEXT_DISPLAY` 设为相对于 CLI 程序目录的包名或子路径。未绑定、缺包或验签失败时保留无头模式。正式签名要求同一团队的 Developer ID Application，CLI 与窗口标识依次为 `org.modavd.cli`、`org.modavd.NextDisplay.lab`。

引擎定义始终使用 `WindowNone` 启动无头进程。独立窗口由 Manager 在处理命令时检查绑定，帮助查询仅在本次调用内复用检查结果。`start --window` 会在开机前验签，启动新窗口前再确认绑定。`window show` 只做一次完整验签，时机是新建进程前或向已有窗口发命令前。`list` 和 `status` 不扫描整个应用包，仍核验当前进程、租约和双向签名挑战。

选定的工作区根可以是符号链接。启动前解析根路径，逐级创建并核对私有目录，拒绝根内的链接。发现记录所在的 `Library/Caches/TemporaryItems/avd/running`  的五级目录必须归当前用户所有。只读查询不修改权限。启动时若旧目录为 0755，会通过已核对的目录描述符收紧到 0700。存在其他用户可写的目录、链接或共享的私有主目录时拒绝启动。

开发时，先在可信的隔离根中完成两个产物的 ad-hoc 签名，再从两者所在的程序目录运行以下示例。清单保存在系统用户临时根的 `mv.peer.<label>`，仅本人可读写。每次重新构建后需要重新生成。只传短标签，禁止把摘要、令牌或路径用作标签。

```sh
umask 077
export MODAVD_NEXT_DISPLAY=NextDisplay.app
label=$(python3 -B -I - <<'PYTHON'
from pathlib import Path
import os, re, secrets, subprocess
root = Path(subprocess.check_output(["getconf", "DARWIN_USER_TEMP_DIR"], text=True).strip()).resolve()
assert root.is_relative_to("/private/var/folders") and root.stat().st_uid == os.getuid()
def digest(name):
    data = subprocess.check_output(["codesign", "-d", "--verbose=4", name], stderr=subprocess.STDOUT)
    return re.search(rb"(?m)^CDHash=([0-9a-f]{40})$", data)[1]
pair = digest("./modavd") + b"\n" + digest("NextDisplay.app") + b"\n"
label = secrets.token_hex(8)
with (root / ("mv.peer." + label)).open("xb") as f:
    f.write(pair)
print(label)
PYTHON
) && export MODAVD_NEXT_PEER_MANIFEST="$label"
./modavd --json help start
./modavd --json start 0 --window
./modavd --json status 0
```

`cmd/modavd-macos` 可在调用 CLI 时传入同一组绑定。检查 `--json help start` 中 `data.commands[]` 的 `name == "start"` 项，在 `options[].flag` 中找到 `--window` 才启用窗口操作。

| 调用 | 行为和结果 |
| --- | --- |
| `start <i> --window` | 无头启动或接管，先核对进程、租约、开机 ID 和首条心跳，再通过 NSWorkspace 打开窗口。已有授权时只查询和激活。直接用本轮授权回执返回启动结果。成功时 `data.instance.window=true`，`window_pid` 是窗口进程。 |
| `start <i> --headless` | 保持原有无头启动方式，不关闭已有窗口。 |
| `status <i>`、`list` | 读取 `data.window` 或 `data.instances[].window`。值表示当前开机有可核验的活动授权，暂时隐藏或画面重连时，只要授权和心跳仍有效，值就保持为真。重连时暂停新输入直到收到新首帧。 |
| `window <i> show\|hide\|detach` | 显示或新开、暂时隐藏、关闭窗口。关窗和分离都不关机。 |
| `start <i> --window --launch <包名>`、`play <i> <包名> [--wait]` | 在 `Active` 后才打开应用。`play` 单独报告客体应用的 `data.game.window`，值为 `drawn`、`timeout` 或 `unavailable`。 |
| `stop <i>` | 先向匹配会话发 `Revoke`。无法确认撤权时记录警告，继续核验和同步客体。关机后只回收本次开机且已退出的窗口记录。仍禁用 `--force`。 |

首次交接后，窗口立即回复 `Preparing`。Manager 通过 `Status` 等待 `Ready`，持久化授权后再提交。等待首帧期间仍可撤权。等待到期返回 `timeout`，主动取消返回 `canceled`。交接前失败会放弃本次启动并清理匹配的未发送记录，可立即重试。回执丢失时查询原会话，绝不重发凭据。若窗口被强制终止，重挂或停止时只回收与同一次开机匹配且经核验已无人使用的端点和输入锁。

`window_protocol=1` 使用私有 Unix socket，每次连接都用审计令牌和代码签名双向鉴权。首次交接只发送一次凭据和一个只读心跳 FD。控制进程退出后，独立的 `/bin/cat -u` 只转发固定的开机 ID 输出流。输入按进程和开机标识隔离，断流或宿主清醒时连续 3 秒无有效心跳会关闭窗口。唤醒后如连接已断，可用 `window <i> show` 重开。需要保留清单供后续命令验证。所有会话关闭后删除自己创建的清单并取消两个环境变量。
