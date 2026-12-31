# macOS（Apple Silicon）

**简体中文** | [English](../en/macos.md) · [返回首页](../../README.md) · [文档目录](README.md)

macOS 版还在开发，没有可下载的整包，要自己装配。只支持 Apple Silicon 和 Android 17 新引擎（`next`，`arm64-v8a`）。

本仓库提供命令行、HTTP API、MCP 和浏览器管理页面。Apple Silicon 桌面端请参阅 [ModAVD-FlutterUI 连接指南](https://github.com/ModAVD/ModAVD-FlutterUI/blob/main/docs/macos-flutter.md)。

## 准备根目录

按 ModAVD 仓库的 [Next 无头测试包](https://github.com/ModAVD/ModAVD/blob/main/docs/macos/NextHeadless.md)构建命令行并装配根目录。装好后的 `sdk` 里有：

| 目录 | 内容 |
| --- | --- |
| `sdk/emulator/` | SDK 工具 37.3.10 |
| `sdk/engine-next/` | ModAVD 自编 Next 或 Android Emulator Preview 37.1.11（`emulators;17204250`） |
| `sdk/platform-tools/` | `adb` |
| `sdk/system-images/` | Android 17 Google Play `arm64-v8a` 系统镜像 |

- `sdk/engine-next` 和 `sdk/emulator` 必须同级。把引擎放进 `sdk/emulator` 会破坏 Google 的资源签名。
- `tools/modavd components fetch --engine next` 只能补齐 `adb` 和系统镜像。缺少引擎或 SDK 工具时，用固定版本的归档重新装配。
- 部分[管理器版本](https://github.com/ModAVD/ModAVDManager/releases)附带 `ModAVDManager-<M>-macos-arm64.zip`（`<M>` 是版本号），里面是 `ModAVD.app`、`tools/modavd` 和 `tools/modavd-manager`，没有引擎、SDK 和独立窗口。
- 由其他程序用 `WithProgram` 绑定的原生工作区，两个程序目录放在工作区外面并保持同级，工作区的 `sdk` 只放 `platform-tools` 和 `system-images`。

## 图形管理器

打开 `ModAVD.app`：

- 放在根目录下时会自动找到根目录，放在别处时用 `--root` 指定。
- 默认用系统浏览器打开界面。加 `--chrome-window` 时用单独的 Chrome 窗口，Chrome 不可用时改用默认浏览器。
- 没有[绑定独立窗口](#独立窗口)时，从页面开机不带窗口，实例在后台运行。
- 状态和 Chrome 配置保存在 `~/Library/Application Support/ModAVD`。
- 对同一根目录再次启动只会重新打开页面。关闭页面后，等运行中的任务结束，管理器才退出。

其他启动参数见[命令行选项](manager.md#命令行选项)。

## 开机和关机

在隔离的测试根目录里运行。下面用空闲编号 `0` 新建实例。省略 `--index` 会自动分配编号，可能与后续命令不一致。若选其他空闲编号，请替换本例和下方窗口示例里的所有实例编号。

```sh
./tools/modavd create --index 0 &&
./tools/modavd start 0 &&
./tools/modavd status 0 &&
./tools/modavd stop 0
```

- `&&` 让命令在出错时停下。若编号已占用，新建会失败，不会启动或关闭已有实例。
- `create` 无头开机完成初始化，同步数据后关机。
- `start` 默认无头，[绑定独立窗口](#独立窗口)后才能用 `--window`。Android 和包管理器都就绪后才返回成功。超时后再运行一次 `start`，会接管同一次开机。
- 原生工作区没有开机守护，客体自行重启后要再运行一次 `start`。
- `stop` 先执行 `sync`，再发送 `emu kill`，等启动器、QEMU、运行记录、锁和三个端口都释放后才算关机完成。核对不了身份时会报错并保留占用。不支持 `--force`。
- 不要手动删除运行锁或租约文件。

实例的 `modavd.toml` 模板只列出在 macOS 上有效的开关，目前只有 `captive_portal_https_url`，作用见[高级设置](advanced.md#modavdtoml)。已有的文件不会改写。从别的电脑带来的 `next_host_composer = "off"` 不起作用，开机时只在日志里提醒。

## 独立窗口

macOS 的 NextDisplay 窗口要求每边不超过 2400 像素，且总像素不超过 2,592,000。2560×1440 等超限尺寸可使用 `--headless` 后台模式。若窗口拒绝打开，请调低尺寸后关机再启动。连接运行中的实例时，优先检查当前硬件宽高。

管理器独立组件没有附带窗口程序。使用配套版本的 [NextDisplay](https://github.com/ModAVD/ModAVD/blob/main/ports/macos/next-display/README.md)，把 `NextDisplay.app` 放在 `ModAVD.app` 与 `tools/` 旁边。三个控制入口的签名标识分别是 `org.modavd.manager`、`org.modavd.manager-cli` 和 `org.modavd.cli`。同团队 Developer ID 签名的程序自动发现并验证窗口，FlutterUI 可直接通过 HTTP 开窗。本地 ad-hoc 安装须先核对来源，按窗口说明运行 `next_display.py` 登记四个签名。移动或升级后重新登记。若外置盘上的签名验证超时，建议把程序放在内置盘，使用 `--root` 选择外置数据。

单独联调 CLI 时可手工绑定。命令行须是 Apple Silicon 上原生的 cgo 构建。

1. 把 `NextDisplay.app` 放在命令行程序所在的目录或它的子目录里。
2. 将环境变量 `MODAVD_NEXT_DISPLAY` 设为它相对于命令行程序目录的路径，例如 `NextDisplay.app`。
3. 给命令行和 `NextDisplay.app` 签名：
   - 正式签名使用同一团队的 Developer ID Application，标识依次为 `org.modavd.cli` 和 `org.modavd.NextDisplay.lab`。
   - 本机开发可以用 ad-hoc 签名，然后[生成配对清单](#本机开发的配对清单)。
4. 运行 `./modavd --json help start`，在 `data.commands[]` 中找到 `name` 为 `start` 的一项。它的 `options[].flag` 里有 `--window`，绑定就成功了。

没有绑定、缺少窗口程序或验签失败时，仍可无头开机。

### 本机开发的配对清单

确认已成功新建上面的测试实例。在同一个可信的隔离根目录里完成两个产物的 ad-hoc 签名，再从两者所在的程序目录运行：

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
) && export MODAVD_NEXT_PEER_MANIFEST="$label" &&
./modavd --json help start &&
./modavd --json start 0 --window &&
./modavd --json status 0
```

清单保存在系统用户临时目录的 `mv.peer.<label>`，仅本人可读写。每次重新构建后都要重新生成。`MODAVD_NEXT_PEER_MANIFEST` 只填短标签，不要把摘要、令牌或路径用作标签。

后续命令也要用到这份清单。所有窗口都关闭后，再删除清单并取消这两个环境变量。

### 窗口命令

配套的 NextDisplay 支持 `set <i> --show-window-fps on`，下次新开窗口时显示最近一秒由 Metal 呈现的新帧数。也可以在“窗口”菜单临时切换。静止画面可能显示零帧。

| 命令 | 行为和结果 |
| --- | --- |
| `start <i> --window` | 无头启动或接管实例，核对进程、租约、开机 ID 和首条心跳后打开窗口。窗口已经打开时只激活它。成功时 `data.instance.window=true`，`window_pid` 是窗口进程。 |
| `start <i> --headless` | 按无头方式启动，不关闭已有窗口。 |
| `status <i>`、`list` | 读取 `data.window` 或 `data.instances[].window`。窗口暂时隐藏或正在重连画面时，只要授权和心跳有效，值仍为真。 |
| `window <i> show\|hide\|detach` | 显示或新开、暂时隐藏、关闭窗口。隐藏和关闭都不会关机。 |
| `start <i> --window --launch <包名> [--wait]` | 窗口就绪后才打开应用。`start` 的说明见[命令行参考](cli.md#start)。 |
| `stop <i>` | 先收回窗口的授权，再同步并关机。 |

## 共享画面和文字输入

只有验证通过的 ModAVD 自编版本（`modavd-17124834`）才传 `-share-vid`。自编引擎同时启用 Vulkan 描述符集批量更新，减少游戏渲染线程同步等待。冷启动实例后生效。Google Preview 继续用 ADB 截图。把配套的已签名动态库放在管理器旁的 `extras/libmodavd_extras.dylib`，本机临时签名构建还要把库一起登记。重开管理器后查看 `/api/info` 的 `live_screenshots` 和 `live_touch`。本机导出的 MaaFramework 6 配置使用私有绑定，实例重启会重新连接。更换实例或移动目录后请重新导出。

输入中文需要与管理器编译时记录的摘要一致的 `extras/modavd-ime.apk`。先点中 Android 输入框。管理器会核对输入法、APK 摘要和客体套接字归属，再转发文字。连接独立窗口期间请在窗口内打字。如果未收到确认，先检查输入框再决定是否重新输入。

## 更新

使用含 `sdk/engine-next`、`NextDisplay.app` 和管理器的 [Next 更新包](../macos/MACOS.md)，保留 `sdk/emulator` 里的 SDK 工具。经典引擎更新包无法更新此布局。远端检查取决于有没有发布兼容附件。临时签名的程序更新后，如已配对的签名变化，需核验新版并重新登记。

在兼容的根目录中，用 `update prepare` 或 `update install` 指定本地签名整包时，必须同时传入 `--package ZIP --sha256 HEX`。`ZIP` 是文件路径，`HEX` 是从独立可信渠道取得的 SHA-256 摘要（64 个十六进制字符）。

## 尚不支持

- 复制、导出和导入实例，以及指定实例存放位置。
- 磁盘命令 `trim`、`compact` 和 `reclaim`，以及给已有实例的数据盘扩容。`disk <i> info` 可以用。
- 按应用走代理、应用保活、应用 root、按键映射和诊断模式。
- 机型预设、自定义 CPU 和 GPU 名称，以及设置实例的语言和时区。
- 手机访问、老板键、托盘和导入游戏。
- 软件渲染。`modavd.toml` 的 `next_render_mode` 只能是 `"auto"` 或 `"hardware"`。`"auto"` 时，`config.ini` 的 `hw.gpu.mode` 须为 `host`。

## 工作方式

每次开机先固定目录、程序和端口，再依次记录 `intent`、`launching`、`bound`、`ready`。两个私有 ADB 服务须指向同一客体。`stop` 重新核对开机标识并记录 `draining` 后才发送 `emu kill`。私有 ADB 服务会保留，供同一工作区的其他实例使用。

引擎始终以无头方式启动，独立窗口在开机后连接：

- **验签**：`start --window` 在开机前验签一次，启动新窗口前再确认绑定。`window show` 在启动窗口或向已有窗口发命令前验签一次。`list` 和 `status` 不扫描应用包，只核验当前进程、租约和双向签名挑战。
- **目录权限**：选定的根目录可以是符号链接，打开时会解析成真实路径。运行目录内的私有文件和目录不允许使用链接。发现记录所在的 `Library/Caches/TemporaryItems/avd/running` 五级目录必须归当前用户所有，启动时会把旧的 0755 目录收紧到 0700。有其他用户可写的目录、链接或共享的私有主目录时拒绝启动。
- **打开窗口**：窗口先回复 `Preparing`，管理器通过 `Status` 等到 `Ready`，保存授权后再提交。等待到期返回 `timeout`，主动取消返回 `canceled`。交接前失败会清理本次未发送的记录，可以立即重试。回执丢失时查询原会话，不会重发凭据。
- **连接**：`window_protocol=1` 使用私有 Unix socket，每次连接都用审计令牌和代码签名双向鉴权。首次交接发送一次性凭据和一个只读心跳描述符。可选的 `commit-v1` 通过独立的私有套接字传递文字和回执。命令行退出后，由独立的 `/bin/cat -u` 转发固定的开机 ID 输出流。
- **断开**：输入按进程和开机标识隔离。断流，或宿主清醒时连续 3 秒没有有效心跳，窗口会关闭。睡眠唤醒后连接已断时，用 `window <i> show` 重新打开。窗口被强制结束后，重新打开窗口或关机时会回收它留下的套接字和输入锁。重连画面时暂停输入，收到新首帧后恢复。
- **关机**：`stop` 向窗口发送 `Revoke`。确认不了时记录警告，然后继续同步和关机。关机后只回收本次开机中已经退出的窗口记录。
