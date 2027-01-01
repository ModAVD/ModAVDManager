# modavd 管理器的 HTTP 接口

**简体中文** | [English](API.en.md)

<!-- API.md 和 API.en.md 逐节对应：改了其中一份，请在同一个 PR 里把另一份也改了。 -->

管理器的 Go 后端对外提供的接口，官方页面（`web/`）和第三方界面都按这份写。改接口时，服务端（`*.go`）、官方页面和这份文档一起改，并守住下面的承诺。字段名、结构和 CLI `--json` 的 `data` 相同（`internal/emu/types.go`）。

## 版本和承诺

官方页面和第三方界面用同一套接口。`GET /api/info` 的 `api_version` 是这套接口的版本，现在是 1；它和命令行的 `protocol` 各算各的。没有 `api_version` 的旧版管理器不在承诺范围内。

- 同一个 `api_version` 里只增加接口、返回字段、事件和任务种类。核心和可选接口要改名、删除或改变含义时，`api_version` 加 1。
- 客户端要忽略返回里不认识的字段、不认识的事件，把不认识的任务 `kind` 当普通任务显示。
- 请求里不认识的字段会回 400，所以新字段要先确认这一版管理器支持再发。
- 判断情况用错误的 `code` 和 `details`。`message`、`advice`、进度文字会跟着语言和版本变。
- 事件 `instances`、`job`、`update`、`proxy`、`apps`、`ping` 的格式在承诺内；`log` 只承诺外层字段。日志文件的内容不承诺。
- 更新换上新版后，管理器会重新启动，地址和令牌都会变。
- 核心和可选接口的主要返回字段，以及事件、任务种类和状态，列在 [testdata/api-v1.txt](testdata/api-v1.txt)，CI 按它检查：少了一项或类型变了就不通过。带 `?` 的字段可能不出现，带 `|null` 的可能是 `null`。还没列进去的有：保存截图、`boss_key_taken`、按键映射、页面状态、老板键、排列窗口、GSF ID、诊断和问题包配置。

第三方界面怎么启动管理器、取得地址和令牌，见「第三方界面怎么连接」。

### 核心

稳定，可以依赖。其中几处也受平台限制，字段的看法见「可选」：

- 数据盘看 `InstanceInfo.engine_caps.disk`：Linux 和 macOS 只能查看占用（`info`）。
- 补全组件和它的许可协议看 `RootInfo.capabilities.components_fetch`。
- 强制关机（`force: true`）看 `InstanceInfo.engine_caps.force_stop`。
- 不带 `headless` 的开机现在会不会打开窗口，看 `Info.window_start`。
- 实时触摸（`input` 的 `touch`）看 `Info.live_touch`，实例还要是新引擎（`InstanceInfo.engine` 为 `next`）。
- 日志的 `kind=crash` 看 `RootInfo.live_logcat_supported`。为 `true` 时（Linux），`kind=logcat` 也改为现读运行中的实例。

| 功能 | 接口 |
| --- | --- |
| 连接信息 | `GET /api/info` |
| 事件流 | `GET /api/events` |
| 任务 | `GET /api/jobs`、`GET /api/jobs/{id}`、`POST /api/jobs/{id}/cancel` |
| 实例列表和详情 | `GET /api/instances`、`GET /api/instances/{i}` |
| 新建、修改、删除 | `POST /api/instances`、`PATCH /api/instances/{i}`、`DELETE /api/instances/{i}` |
| 重做失败的新建、复制 | `POST /api/instances/{i}/resume`、`POST /api/instances/{i}/clone` |
| 开机、关机 | `POST /api/instances/{i}/start`、`POST /api/instances/{i}/stop` |
| 装应用、列应用、打开应用 | `POST /api/instances/{i}/install`、`POST /api/instances/{i}/install/pick`、`POST /api/instances/{i}/launch`、`GET /api/instances/{i}/packages`、`GET /api/instances/{i}/apps`、`GET /api/app-icons/{hash}` |
| 仅首次安装指定包名的应用 | `POST /api/instances/{i}/install-new/{package}` | `GET /api/info` → `install_new_package` |
| 截图、点击输入 | `GET /api/instances/{i}/screenshot`、`POST /api/instances/{i}/screenshot`、`POST /api/instances/{i}/input` |
| 日志 | `GET /api/instances/{i}/log` |
| 数据盘 | `GET /api/instances/{i}/disk`、`POST /api/instances/{i}/disk-compact`、`POST /api/instances/{i}/disk-reclaim` |
| 电脑检查、存储用量 | `GET /api/check`、`GET /api/usage` |
| 组件 | `GET /api/components`、`GET /api/components/license`、`GET /api/components/source`、`PUT /api/components/source`、`POST /api/components/fetch` |

### 可选

同样稳定，但受平台、引擎或镜像限制。调用前先看第三列的字段，名字和 [testdata/api-v1.txt](testdata/api-v1.txt) 里的一样：`Info` 是 `GET /api/info` 的返回，`RootInfo` 是其中的 `root`，`EngineOption` 是 `root.engines` 的一项，`InstanceInfo` 是一台实例，`DeviceOptions` 来自 `device-options`，`ComponentsResult`（其中的 `play_store` 是 `PlayStoreStatus`）来自 `GET /api/components`，`UpdateView` 来自 `GET /api/update`。

- 字段是 `false`：这台电脑或这台实例做不到，调用会回 422 `unsupported`，或者任务以 `unsupported` 失败（只读的查询不一定拒绝）。
- 没有字段：`api-v1.txt` 里带 `?` 的字段是 `false` 时会省略，按 `false` 处理。不带 `?` 的字段（`capabilities`、`window_start` 和 `engine_caps` 里的大多数）总会给出，没有就说明管理器版本较旧，还不会报告这一项，按 422 处理即可。
- 字段是 `true` 只说明这一版支持。缺组件、没开机、设置里关掉了这类情况，调用时仍会返回 `not_ready`、`busy` 等错误和处理建议。
- 经典实例（安卓 14）没有 `engine_caps`，表示各项功能都不受引擎限制，只有 `window_detach`、`window_fps`、`app_root` 和 `device_profile` 是新引擎才有的。

| 功能 | 接口 | 先看 |
| --- | --- | --- |
| 移除外部实例登记 | `POST /api/instances/{i}/forget-storage` | `EngineOption.storage_dir`，外部实例的 `storage_unavailable` 为 `true` 且未标记 `storage_removing` |
| 机型预设、图形后端 | `GET /api/instances/{i}/device-options` | 机型看 `InstanceInfo.engine_caps.device_profile`，这台现在能不能选看 `DeviceOptions.profile_available`；图形后端看 `InstanceInfo.engine_caps.graphics_backends`，这台现在能不能选 OpenGL 看 `DeviceOptions.opengl_available` |
| 按实例选择显卡 | `GET /api/host-gpus` | `Info.host_gpu_supported` |
| 按应用走代理 | `GET /api/instances/{i}/proxy`、`PUT /api/instances/{i}/proxy`、`GET /api/proxy/suggest`、`POST /api/proxy/probe` | `InstanceInfo.engine_caps.app_proxy` |
| 导入游戏 | `GET /api/game-sources`、`POST /api/game-sources/pick`、`POST /api/game-sources/adb`、`POST /api/game-sources/browse`、`POST /api/game-sources/browse/end`、`POST /api/game-sources/estimate`、`POST /api/instances/{i}/import-game` | `RootInfo.game_import_supported` |
| Play 商店 | `POST /api/instances/{i}/playstore-install`、`POST /api/instances/{i}/playstore-uninstall`、`GET /api/instances/{i}/playstore-gsfid`、`POST /api/components/import-playstore` | 安装和移除看 `InstanceInfo.engine_caps.play_store`，GSF ID 看 `EngineOption.play_store`，导入文件看 `PlayStoreStatus.install_supported` |
| 应用 root | `GET /api/instances/{i}/app-root`、`POST /api/instances/{i}/app-root` | `InstanceInfo.engine_caps.app_root` |
| 恢复执行桥 | `POST /api/instances/{i}/bridge-restore` | `InstanceInfo.engine_caps.bridge` 和 `InstanceInfo.bridge_recovery` |
| 按键映射（原生方案） | `GET /api/instances/{i}/keymap`、`PUT /api/instances/{i}/keymap`、`GET /api/instances/{i}/keymap/capabilities`、`POST /api/instances/{i}/keymap/import`、`POST /api/instances/{i}/keymap/replace`、`POST /api/instances/{i}/keymap/undo-replace`、`POST /api/instances/{i}/keymap/restore-v1`、`GET /api/instances/{i}/keymap/export`、`GET /api/instances/{i}/keymap/macro-backups`、`GET /api/instances/{i}/keymap/macro-backups/{revision}`、`POST /api/keymap/draft-export`、`POST /api/keymap/native-preview`、`GET /api/instances/{i}/keymap/recordings`、`PUT /api/instances/{i}/keymap/recordings`、`POST /api/keymap/recordings/preview`、`POST /api/keymap/recordings/macro` | `RootInfo.keymap_supported` 和 `InstanceInfo.engine_caps.keymap_manage`。为 `false` 时仍能读写方案，只是管理器不知道窗口有没有执行 |
| 问题包和诊断 | `GET /api/diag/recent-instances`、`POST /api/diag/collect`、`GET /api/diag/report-config`、`GET /api/instances/{i}/diagnostics/preview` | `RootInfo.capabilities.reports`，清理预览看 `InstanceInfo.engine_caps.diagnostics`，`bug_report` 看 `Info.bug_report_supported` |
| 更新 | `GET /api/update`、`POST /api/update/check`、`POST /api/update/settings`、`POST /api/update/apply` | `RootInfo.capabilities.update`，保存 CDK、token 和选 Mirror 酱看 `RootInfo.capabilities.update_credentials`，在管理器里安装看 `UpdateView.can_install` |
| 窗口和老板键 | `POST /api/instances/{i}/window`、`POST /api/instances/{i}/window/hide`、`DELETE /api/instances/{i}/window`、`POST /api/windows/arrange`、`GET /api/boss-keys`、`POST /api/boss-keys/check` | 打开窗口看 `InstanceInfo.engine_caps.window_show`，隐藏窗口看 `InstanceInfo.engine_caps.window_hide`，关闭窗口看 `InstanceInfo.engine_caps.window_detach`，排列看 `RootInfo.arrange_windows_supported`，老板键看 `GET /api/boss-keys` 的 `supported` |
| 用户设置 | `GET /api/locale`、`PUT /api/locale`、`GET /api/theme`、`PUT /api/theme`、`GET /api/page-state`、`PUT /api/page-state`、`GET /api/boot-count`、`PUT /api/boot-count` | 各平台都有，有 `Info.api_version` 就能用 |
| 打开目录 | `POST /api/open` | `RootInfo.capabilities.open_folders`；`windows-features`、`firewall`、`module-source` 看 `RootInfo.capabilities.windows_features` |

### 实验

可以调用，不在承诺内，可能改或删。第三列的看法同上。

| 功能 | 接口 | 先看 |
| --- | --- | --- |
| Windows Next 实例归档 | `POST /api/instances/{i}/export`, `POST /api/instances/import` | `RootInfo.instance_archive_supported` |
| 发送到桌面（仅 Windows） | `POST /api/instances/{i}/shortcut` | `Info.desktop_shortcut` |
| 前台图层帧率 | `GET /api/instances/{i}/layer-fps` | 各平台都有，实例要已经开机：`InstanceInfo.booted` |
| 补帧组件 | `GET /api/components/framegen-license`、`POST /api/components/fetch-framegen`、`POST /api/components/remove-framegen`、`GET /api/components/framegen-capabilities` | `RootInfo.capabilities.frame_generation`，窗口程序带不带这个功能看 `ComponentsResult.frame_generation.supported` |
| KernelSU | `POST /api/instances/{i}/ksu-install`、`POST /api/instances/{i}/ksu-uninstall`、`GET /api/instances/{i}/ksu-modules`、`POST /api/instances/{i}/ksu-modules/install`、`POST /api/instances/{i}/ksu-modules/remove`、`POST /api/components/import-ksu`、`POST /api/components/fetch-ksu` | `InstanceInfo.engine_caps.kernelsu`，组件看 `ComponentsResult.kernelsu.install_supported` |
| 批量新建的批次 | `GET /api/create-batches/{id}`、`POST /api/create-batches/{id}/cancel` | 各平台都有，编号来自 `POST /api/instances` |
| 报告 GLES 3.2 | `POST /api/instances/{i}/gles32-on`、`POST /api/instances/{i}/gles32-off` | `InstanceInfo.engine_caps.gles32` |
| 从雷电、MuMu 转换按键方案 | `POST /api/instances/{i}/keymap/vendor-preview`、`POST /api/instances/{i}/keymap/vendor-draft`、`POST /api/keymap/vendor-preview`、`GET /api/keymap/vendor-sources`、`POST /api/keymap/ldplayer-macro-preview` | `RootInfo.keymap_supported` 和 `InstanceInfo.engine_caps.keymap_manage` |

### 内部

只给官方管理器用，第三方界面不要调用。

| 功能 | 接口 |
| --- | --- |
| 官方管理器窗口 | `POST /api/window` |
| 更新后的结果交接 | `POST /api/update/handoff/take`、`POST /api/update/handoff/receive` |
| 经典实例迁移提示 | `POST /api/classic-migration-hint` |
| 清理预览版旧组件 | `GET /api/components/legacy`、`POST /api/components/prune-legacy` |
| 手机访问（见「手机访问」） | `GET /api/phone`、`PUT /api/phone`、`POST /api/phone/network`、`POST /api/phone/pairing`、`POST /api/phone/request/{id}/refuse`、`PATCH /api/phone/devices/{id}`、`DELETE /api/phone/devices/{id}`、`POST /api/phone/devices/{id}/disconnect`、`POST /api/phone/devices/{id}/restore`、`POST /api/phone/remote`、`PATCH /api/phone/remote`、`DELETE /api/phone/remote`、`POST /api/phone/confirm/{id}` |

## 连接与安全

- 服务只监听 `127.0.0.1:<端口>`（默认随机端口）。一个服务只管一个根目录，根目录在启动时定。
- 启动器打开 `/?t=<令牌>`：服务回 `Set-Cookie: modavd_ui_<端口>=<令牌>; HttpOnly; SameSite=Strict; Path=/` 和 302 跳到 `/`。令牌每次启动随机生成（32 字节）。cookie 名带端口：cookie 只按主机分、不按端口分，所有管理器窗口又共用一个 Edge 配置，同名的话后开的管理器会把先开的那个顶掉。
- 所有 `/api/*` 都要带这个 cookie，没有或不对回 401。
- `Host` 不是 `127.0.0.1:<端口>` 或 `localhost:<端口>` 的请求一律 403（防 DNS 重绑定）。
- 非 GET 请求：`Origin` 必须是本服务自己的地址（浏览器会带，别的客户端要自己加上），否则 403；请求体是 JSON（`Content-Type: application/json`），上传 APK 和导入 Google Play 商店的文件例外。
- 静态文件 `/`、`/app.css`、`/js/*`、`/assets/*` 不要 cookie（页面要先加载才能带 cookie），但同样校验 Host。
- 手机用的是另一个监听口、另一套接口和钥匙，见「手机访问」。这里的接口、令牌和 cookie 在那边都无效，反过来也一样。

## 第三方界面怎么连接

界面不用自带管理器内核：启动 ModAVD 根目录里的管理器，再连它的接口。这一节写的启动选项、状态文件的位置和字段，和核心接口一样在 `api_version` 的承诺内。

1. **启动管理器。** 运行根目录里的管理器，带上 `--root` 和 `--no-window`，例如 `D:\ModAVD\ModAVD.exe --root D:\ModAVD --no-window`。Windows 上如果界面自己带了托盘图标，新开管理器时可以加上 `--no-tray`：管理器不放托盘图标，也不注册老板键，退出时机见下面「另外要注意」。同根目录已经开着的管理器不受这个选项影响。旧版管理器不认识这个选项，会以退出码 2 退出：先重定向标准输出运行一次 `--help`，输出里有 `--no-tray` 再加。
   - 不用先判断它开没开：这个根目录已经有管理器在运行，或者正在更新时，新启动的这个不打开窗口，直接以退出码 0 退出。
   - 启动成功的管理器会一直运行，不要等它退出。退出码不是 0 才是启动失败。Windows 上启动失败时先弹出说明原因的提示框，用户关掉后才退出；把标准错误重定向到管道或文件就不弹框，原因写在那里。
2. **读状态文件。** 管理器可以连接以后，写一个 `ui-<16 位十六进制>.json`：

   | 系统 | 所在文件夹 |
   | --- | --- |
   | Windows | `%LOCALAPPDATA%\ModAVD` |
   | macOS | `~/Library/Application Support/ModAVD` |
   | Linux | `$XDG_CACHE_HOME/ModAVD`，没设这个变量时是 `~/.cache/ModAVD` |

   ```json
   {"pid":12345,"url":"http://127.0.0.1:51234/","port":51234,"token":"…","root":"D:\\ModAVD","started_at":"2026-12-25T20:00:00+01:00"}
   ```

   - 每个根目录一份。文件名里的那一串不用自己算：逐个读 `ui-*.json`，取 `root` 是这个根目录的那份（Windows 上比较时不分大小写；macOS、Linux 上路径可能经过符号链接，按是不是同一个文件夹比较）。
   - 刚启动时文件可能还没写好，隔一会儿再读，读到为止。文件是写完整再换上的，不会读到半份。
   - 管理器正常退出时会删掉它；被强行结束的会留下旧的，下次启动时清掉。所以读到文件不等于管理器还在，以连得上为准。
3. **连接。** 每个请求带 `Cookie: modavd_ui_<port>=<token>`；不是 GET 的请求再带 `Origin: http://127.0.0.1:<port>`。先取 `GET /api/info`，确认 `api_version` 是自己支持的、`root.root` 是要的根目录，再连 `GET /api/events`，界面开着时一直连着。
4. **断了重新连。** 事件流断开、连不上或回 401 时，回到第 2 步重新读状态文件，用新的地址和令牌。更新时也是这样：管理器退出、换包、按原来的选项（包括 `--no-window` 和 `--no-tray`）重新打开，这期间没有状态文件，每隔一两秒读一次。等了几分钟还没有，问过用户再从第 1 步开始：也可能是用户自己退出了管理器。

另外要注意：

- 令牌能完全控制这个根目录。不要写进命令行参数、环境变量、日志和问题包。
- Windows 上管理器在托盘里有图标，界面关掉以后它继续运行，由用户在托盘里点「退出」。macOS、Linux，以及 Windows 上加了 `--no-tray` 或托盘图标放不成的时候，60 秒没有事件流连着，管理器做完正在跑的任务就退出，开着手机访问时不退出。Linux 整包的管理器自己打开的 FlutterUI、更新前后一直开着的 FlutterUI，以及再次运行 `modavd-gui` 时已经开着的 FlutterUI，开着时管理器不退出，关掉约 5 秒后才退出。
- 网页形式的界面不在这一版的范围里：不是 GET 的请求只接受管理器自己的地址作 `Origin`，管理器也不托管第三方的页面。这类界面要自带后端，由后端提供页面。

## 错误

HTTP 和任务的 `error.output` 是可选字符串，保存日志、命令输出和退出码等原文，无内容时省略。页面只在「问题反馈」的「详细信息」中显示。

HTTP 4xx / 5xx，体为 `{"error":{"code":"…","message":"…","advice":"…","details":{…},"output":"…"}}`。`code` 是 `internal/errs` 的错误码。`details` 只在有额外的机读信息时出现，例如开机失败时的客体现场目录 `boot_diag_dir`，应用安装器离线恢复已备份覆盖层时的 `overlay_backup_dir`，或新引擎的新建 / 开机缺组件时的 `missing_components`（逗号分开的组件 ID，如 `system-image`、`emulator`：前者可以下载，后者只能换整包）。任务（jobs）的 `error` 使用相同结构；任务中途因为磁盘写满而失败、又没有别的 `reason` 时，`details.reason` 是 `disk_full`，`details.volume` 是写满的盘（如 `C:`，不一定是根目录所在的盘；说不出时为空串）。开机或新建以 `timeout` 失败而 `details.reason` 是 `adb_unavailable` 时，安卓其实已开机并在运行，只是 adb 连不上（见 `InstanceInfo.adb_unavailable`）；开机失败时实例照常运行。命令行 `bridge <i> recover-installer --json` 成功且有备份时，`BridgeResult` 也包含可选的 `overlay_backup_dir`。状态码：

| code | HTTP |
| --- | --- |
| `usage`、`invalid_argument` | 400 |
| `unauthorized`（没登录：cookie 没有或不对） | 401 |
| `forbidden`（Host 或 Origin 不是本服务） | 403 |
| `not_found` | 404 |
| `busy`、`already_exists`、`port_conflict` | 409 |
| `not_ready`、`precheck_failed`、`unsupported` | 422 |
| `canceled` | 499 |
| `launch_failed`、`insufficient_memory`、`update_unavailable`、`update_rejected`、`proxy_unavailable` | 502 |
| `timeout` | 504 |
| 其余 | 500 |

## 接口

### 按键映射

Windows 上的 `keymap_supported` 表示管理器可读写实例的本地方案。「按键映射」还要求已知引擎的 `engine_caps.keymap_manage` 为真，旧版能力表缺此字段时沿用 `keymap`，经典实例可省略能力表。入口可用不代表窗口已执行方案。

在 `/api/instances/{i}/keymap/recordings` 用 GET 读取独立的 `modavd-record` 录制库，用 PUT 整库保存，均可离线使用。PUT 的 `?revision=N` 应与正文和磁盘版本一致，过期写入返回 `revision_conflict`。同一格式 POST 到 `/api/keymap/recordings/preview` 校验，或 POST 到 `/api/keymap/recordings/macro` 将一条录制按原始时间转换为单次宏。两个 POST 都不落盘。无法表示的事件或超过 256 步、60 秒的时间轴会被拒绝。

POST 到 `/api/keymap/native-preview` 使用与原生导入相同的校验，返回完整的 v1 或 v2 交换对象，不读写实例。原生方案用 `format=modavd-keymap`，独立宏用 `format=modavd-macro` 和 `schemaVersion=2`。确认后发送同一份文件。

在 `/api/instances/{i}/keymap` 上，GET 读取文档，PUT 携带 `?revision=N` 和修改后的完整文档保存。POST 到 `keymap/import?revision=N` 导入原生交换文件中的方案副本；GET `keymap/export?profile=ID` 导出指定方案，省略 `profile` 导出全部。版本冲突返回 409。POST 到 `/api/keymap/draft-export` 可将有效的草稿导出为原生交换文件，方便重新加载后导入方案副本。导出草稿无需匹配当前版本。响应中的方案名称及绑定保留原文。运行时的生效状态在模拟器窗口查看。

- GET `keymap/export?macro=ID` 导出一个宏，`?macro=` 导出全部宏。`profile` 和 `macro` 互斥。指定方案只带它引用的宏，无依赖时导出 v1；宏库为空时导出全部方案也是 v1。跨实例复制可附上来源的 `revision=N`，期间来源版本变化返回 409。导入副本重建全部标识和内部引用。
- POST `keymap/replace?profile=ID&revision=N` 用一套原生方案替换目标。替换当前选择会停用映射。下一次写入前可用空请求体 POST `keymap/undo-replace?revision=N`，恢复原方案和启用状态并移除替换时新增的宏。
- GET `keymap/macro-backups` 返回可取回宏的 v2 备份版本号，从新到旧。GET `keymap/macro-backups/{revision}` 把这份备份的整个宏库导出成独立的宏文件。两个接口都只读，不改实例。
- 首次从 v1 升级到 v2 时，确认后在 PUT 或原生导入、替换的请求中加 `upgrade=2`。升级成功会带回 `v1BackupRevision`。用空请求体 POST `keymap/restore-v1?revision=N` 会先备份当前内容再恢复升级前文档。两次切换均产生新修订，备份失败则不切换。
- 如果恢复时因客体 Esc 或「滑动到鼠标位置」能力不足返回 `not_ready` 和 `details.reason=restore_requires_disable`，可在用户另行确认后用同一修订号追加 `&disabled=1` 重试。仅恢复接口接受该参数，保留绑定但清空启用选择。重新启用仍需窗口核验。
- 新增、修改或启用包含 `swipeToCursor` 的方案要求配对的新引擎窗口报告 `source=live`、`runtime`，且 `execute`、`edit` 均含 `keymap.v1` 和 `swipeToCursor.v1`。见[按键方案规范](../../docs/protocols/keymap.md#版本-1-字段)。
- 新增、修改或启用宏要求新引擎窗口已配对，`source=live`，带 `runtime`，且 `execute`、`edit` 均含 `keymap.v2` 和 `macro.once.v2`。使用 `mode=pressRelease` 的宏还需要两处都含 `macro.pressRelease.v2`。离线时仍可停用映射和导出。参见[原生宏格式](../keymap/README.md#版本-2-的原生宏)。

POST 到 `/api/keymap/vendor-preview?vendor=ldplayer&rotation=0&keyboardLayout=us-qwerty` 可预览厂商方案。请求体是源文件，预览返回格式、逐项决定、参考画面和可用候选方案。识别的普通按键用 `key` 和 `secondKey` 返回，方向键用 `keys` 返回。支持的雷电方向盘会生成 `ldPlayerJoystick` 动作，需要支持雷电方向盘的模拟器。雷电方案在宽高同时省略时从文件读取。将文件和相同参数发到实例的 `keymap/import`，附 `revision=N` 写入独立副本。存在省略项时须显式传 `allowPartial=1`。

通用端点 `/api/keymap/vendor-preview` 使用基础动作集。管理器向导将相同请求发到 `POST /api/instances/{i}/keymap/vendor-preview`，以目标实例为准生成候选方案。

`GET /api/instances/{i}/keymap/capabilities` 返回 `protocol`（1）、`source`（`live`、`offline` 或 `unknown`）、能力标识数组 `execute` 和 `edit`，以及两者共用的 `guestKeys`（当前为 `["ESCAPE"]` 或 `[]`）。`reason` 是可选字符串，只在来源给不出能力时出现。目前用于「未核验新引擎窗口的按键映射能力」：新引擎的 `source` 为 `unknown` 或 `offline` 时都可能携带。经典实例的输出不变，不出现该字段。客体键（经典 Esc，新引擎 Android 返回）的导入要求协议为 1，两个能力数组均含 `guestKey.v1`，且 `guestKeys` 含 `ESCAPE`，均区分大小写。条件不足的短按引用行报告 `runtime_capability_required`，在雷电失焦后仍按住 Escape 的行报告 `incompatible_key_cancel`。新引擎已确认客体键能力时，雷电短按 Esc 的输出将变为 Android 返回，报告 `incompatible_key_output`，不能直接导入。以上三种预览原因在 `vendorOrigin` 中记为 `unsupported_action`。

新版新引擎窗口另报可选的 `runtime`，仅当同一主窗口的协议和 `guestEpoch`、本次启动标识及引擎进程都匹配时返回。`state` 为 `active` 时才有 `appliedRevision` 和 `activeProfileId`，须与所读文件的版本、启用开关和方案 ID 一起核对。其余值为 `loading`、`disabled`、`paused`、`guest_stopped`、`editing`、`text`、`incompatible`、`unsupported` 或 `unavailable`。没有 `runtime` 时不推断已生效。

POST 到 `/api/keymap/ldplayer-macro-preview` 接收不超过 64 KiB 的 UTF-8 宏文本，返回 `family=ldplayer-macro-text` 的单行预览，没有导入或改写候选。完整雷电方案中的 `cyclic_reference` 指向宏循环或最终进入循环的引用，`self_reference` 仍单独报告。

有候选方案的实例预览会返回 `candidateHash`。向导将它与 `revision` 一起传给实例的 `keymap/import`。服务端重新计算候选方案，新引擎还校验完整源文件、实例、选项、能力、窗口进程和创建时间，以及配对窗口的启动标识和客体代次。若摘要不同则返回 409，客户端须重新预览。省略 `candidateHash` 的厂商导入沿用通用预览的基础动作集。

GET `/api/keymap/vendor-sources?vendor=ldplayer` 列出安装，带 `sourceInstall` 时列出该安装的实例，再带 `sourceIndex` 时列出可选方案。雷电方案按源实例记录的应用筛选。MuMu 返回安装共享的方案。对于本机方案，预览和导入都传 `sourceInstall`、`sourceIndex` 和 `sourceFile`，无需文件请求体。导入还须附上预览返回的 `sourceHash`。源文件在预览后有变更时返回 409。

预览行可带 `features` 数组，值为 `fixed_point`、`tap_sequence`、`key_reference`、`key_release`、`multi_touch` 或 `mouse_input`。导入资格由 `supported` 与 `reason` 表示。可选的 `references` 数组中，每项有被引用的 `key`。该键唯一对应到源方案的某行时，同时写入从 1 开始的 `row`。

雷电宏预览行可带 `diagnostics` 数组。每项包含宏正文中从 1 开始的 `line` 和机器可读的 `code`，例如 `missing_target` 或 `duplicate_onup`。同一宏可以报告多个问题。行内可附 `macroBasis`，记录宏声明的基准宽高。预览的 `viewport` 给出方案的参考画面。客户端遇到未知诊断代码时仍应展示该行已有的转换结果。

雷电宏通过语法检查后，预览行可带 `macroTimeline`。每步包含原始行号 `line`、阶段 `phase`（`down` 或 `up`）、指令 `op` 和本阶段内此前各条 `wait` 的累计毫秒数 `offsetMs`。按指令附带规范化的 `key`、触点编号 `slot` 或本次等待时长 `waitMs`。相同偏移的步骤按源顺序排列。该字段仅描述源程序，导入以 `supported` 和候选方案为准。

步骤还可带源坐标 `from`、`to`（均为 `[x, y]`）、点按时间参数 `touchTimeMs` 和引用的目标行号 `targetRow`。仅当引用唯一指向另一行时才有行号。坐标保留源参数，即使有越界诊断也不裁切。`touchTimeMs` 不能用作原生动作的按住时长。

若实例支持改写，雷电预览会返回 `draftHash`，相应行提供可选的原生动作 `rewrite`。这些行仍为 `supported=false`，保留原有原因，不计入 `candidate`。逐项确认行为差异后，向 `POST /api/instances/{i}/keymap/vendor-draft` 重发预览参数和文件（本机来源只传相同的来源参数），附上 `draftHash`，每个所选行传一个 `rewrite=N`（从 1 开始）。至少选一行，不能重复。仍有省略项时须传 `allowPartial=1`。

服务端重读来源，核对原始内容、目标实例、预览选项、窗口能力和改写结果。摘要不符时返回 409，须重新预览。成功时返回含兼容项和所选改写的原生交换文件，不写实例，无需 `revision` 或 `candidateHash`。实例的 `keymap/import` 拒绝 `draftHash`、`rewrite` 和 `macros`。

当预览返回 `macroDraft=true`，且所有选中行均能改写为 `sequence` 时，可在 `vendor-draft` 中附上 `macros=1`。返回独立的 v2 宏文件，不带绑定。此时省略项包括所有未勾选的行，含原本可直接导入的行，须按此范围重新确认 `allowPartial`。

通过校验的 `size W H` 加单条 `touch X Y` 可返回 `sourcePoint: [x, y]`。两个整像素坐标用 `X/W` 和 `Y/H` 估算该操作在参考画面上的落点。缺少 `size` 或包含其他操作时省略该字段。带时间参数的 `touch X Y T` 还要求 `size` 与参考画面宽高一致。带落点的宏仅可预览，导入时省略。Android 动态更改显示尺寸后，实际客体坐标可能不同。

宏返回落点时，预览会在 `touch` 指令所在行给出诊断。无时间参数的 `touch X Y` 报告 `unmapped_tap_retrigger`，表示尚未验证能同时保留短触点和密集重按的原生点按设置。带时间参数的 `touch X Y T` 报告 `unmapped_touch_time`，表示 `T` 不能直接用作原生点按的触点持续时长。

`incompatible_retrigger` 表示该行已确认与 ModAVD 的运行中重按行为不兼容。`incompatible_shared_touch` 表示雷电固定点别名与目标键同时按住时共用一个触点，松开任一键就会抬起该触点。预览省略该别名，并用同一诊断代码标明引用所在的宏行。这两种原因只用于预览，实例文档及交换文件的 `vendorOrigin` 均使用 `unsupported_action`。

| 方法 | 路径 | 请求 | 返回 |
| --- | --- | --- | --- |
| GET | `/api/info` | | `{"version","protocol","api_version","root":RootInfo,"live_screenshots":bool,"live_touch"?:bool,"bug_report_supported":bool,"host_gpu_supported"?:bool,"game_sessions"?:bool,"apk_dialog"?:bool,"install_new_package"?:bool,"window_start":bool,"desktop_shortcut"?:bool}`。`window_start` 为 `true` 时，不带 `headless` 的开机现在会打开窗口：Windows 总是 `true`；Linux 要有 X11 或 XWayland，并装好窗口程序；macOS 要绑定独立窗口并通过签名校验（为此只在这里给出，实例列表里没有）。`apk_dialog` 为 `true` 时可以用 `POST /api/instances/{i}/install/pick`（仅 Windows）；`host_gpu_supported` 为 `true` 表示支持按实例选择宿主机物理显卡（仅 Windows） |
| GET | `/api/usage` | | 存储用量，与 `modavd usage --json` 的 `data` 相同 |
| GET | `/api/locale` | | `{"language","preference","system","languages":[{code,name}],"messages"}`：管理器现在用的语言（`zh-CN` / `en`）、设置里选的（`auto` 是跟随系统）、跟随系统时会选哪种、可选的语言，以及页面自己那部分字符串的译文（键是中文原文，中文时是 `{}`）。后端发给页面的文字（错误、进度、日志、检查项）已经按 `language` 翻好；命令行 `--json`、MCP、日志和问题包不翻，照旧是中文 |
| PUT | `/api/locale` | `{preference: "auto"\|"zh-CN"\|"en"}` | 同上；记进这个 Windows 用户的 `%LOCALAPPDATA%\ModAVD\language.json`（命令行也按它选），管理器马上换语言，页面随后重新加载。之后在 Windows 上打开的新引擎窗口带上 `MODAVD_LANG=<language>`，已经打开的窗口不变 |
| GET | `/api/theme` | | `{"preference","saved","color"}`：界面主题（`system` 跟随系统 / `light` / `dark`），`saved` 是 `false` 时还没存过（按 `system`），页面会把自己浏览器里旧的选择搬过来一次。`color` 是界面颜色，空串为默认；只给官方页面用，含义见 `web/js/palette.js` 的 `byId`。`index.html` 下发时已经把这两样写进 `<html>`（`data-theme`、`data-color`） |
| PUT | `/api/theme` | `{preference?: "system"\|"light"\|"dark", color?}`，至少给一样 | 同上；记进这个 Windows 用户的 `%LOCALAPPDATA%\ModAVD\theme.json`。之后开的实例（管理器、命令行、AUTO-MAS 通过命令行开的都算）启动模拟器时带上 `MODAVD_THEME=<它>`，模拟器标题栏和开机遮罩画的标题栏按它配色；已经开着的实例下次开机才换 |
| GET | `/api/page-state` | | `{"layout":{"mode","base","sizes","order"},"seen","apps","preview_fps"}`：页面要跨重启记住的东西。`layout` 是实例卡片怎么排：`mode` 是 `auto`（没存过时）/ `free` / `list`，`base` 是自定义排列的基准列宽（整数 250–320，没存过是 285），`sizes` 是实例编号到卡片大小 `S` / `M` / `L` / `X`（没存过是 `{}`），`order` 是实例编号的先后（没存过是 `[]`）。`seen` 是看过的提醒，键由页面自己起，新的在后（没存过是 `[]`）；和某台实例有关的键以「编号:」开头。`apps` 是实例编号到用户为这张卡片勾选的应用包名（按显示的先后），没勾选过的实例不在里面，全部取消勾选的是 `[]`（没存过是 `{}`）。`preview_fps` 是 Windows 前台放大预览的帧率上限（15、30 或 60，默认 15），不是模拟器自己的帧率。删掉实例时，它的编号从 `sizes`、`order` 和 `apps` 里去掉，它的键从 `seen` 里去掉。文件在、但一时打不开时回 500 `internal` |
| PUT | `/api/page-state` | `{layout?: {mode, base, sizes?, order?}, see?: [string], unsee?: [string], apps?: {"<i>": [string]}, preview_fps?: number}`，至少给一样 | 同上；`layout` 和 `apps` 各自整个换掉存着的，`see` 把键加进 `seen` 的末尾，`unsee` 把键从 `seen` 里去掉，没给的不动，一样都没给回 400 `usage`。`layout` 里 `mode`、`base` 必填；`sizes`、`order` 里的编号要能用（0–9，5 除外），`order` 不能重复；`see`、`unsee` 一次各最多 200 条，每条 1–300 个字符；`seen` 只留最近 200 条；`apps` 里每台实例最多 200 个包名，不能重复；`preview_fps` 只能是 15、30 或 60；不合格回 400 `invalid_argument`，什么都不改。整个请求体受通用的 64 KiB 限制。记进这个 Windows 用户的 `%LOCALAPPDATA%\ModAVD\page-state.json`，按根目录分开存，最多记 20 个根目录 |
| GET | `/api/boot-count` | | `{"enabled"}`：开机后的使用统计开着没有，没选过是 `true`（上报的字段见 `internal/bootcount`） |
| PUT | `/api/boot-count` | `{enabled: bool}` | 同上；记进这个系统用户的设置目录（Windows 是 `%LOCALAPPDATA%\ModAVD\boot-count.json`），命令行开机也照它 |
| GET | `/api/instances` | | `ListResult`，另有这台电脑当时的内存 `host_memory: {total_bytes, available_bytes}`（读不到时没有这个字段）。事件 `instances` 的内容相同 |
| GET | `/api/instances/{i}` | | `InstanceInfo` `created_at` 是可选的创建标记，来自当前实例元数据。客户端可用它核对同一根目录下已保存的编号。缺少标记或标记改变时，请重新选择实例。时间精度为秒，不能单独证明身份。 |
| POST | `/api/classic-migration-hint` | `{}` | 管理器界面只在支持新建安卓 17 实例的宿主上接受经典实例开机后才尝试占用一次迁移提示；非 Windows 返回 404。首次返回 `{"show":true}`，之后返回 `{"show":false}`；设置跨实例、根目录和管理器重启保留，不影响开机。 |
| POST | `/api/instances` | `{title?, index?, count?, storage_dir?, engine?, memory_mb?, cpu?, data_partition_gb?, fps?, resolution?, width?, height?, dpi?, orientation?: string, language?: string, time_zone?: string}` | 202 `Job`（`kind` 是 `create`：不给 `data_partition_gb` 是自动扩盘（256 GB），给了是指定大小；后台开机做完初始化再关机，要几分钟；没给 `index` 时服务端先选好编号，`Job.index` 就是新实例的；结果是 `InstanceInfo`）。`engine` 在 Windows 上只接受 `next`（新引擎，省略时也是它；`classic` 回 400，提示不再支持新建安卓 14 实例，已有的实例照常能用）；Linux 和 macOS 同样只能新建 `next`，`classic` 回 422 `unsupported`。实例建好后不能换引擎。新引擎实例自带 Google Play 商店，经典实例建好后可用 `playstore-install` 安装。创建请求没有 `play_store` 字段，给了回 400。`count` 是一次建几台（1–9，不给是 1，不能和 `index` 一起给）：大于 1 时服务端先取好这么多个空闲编号（不够就 409 `busy`，一台不建），一次登记该批所有 `create` 任务，回 202 `CreateBatch`；任务一台做完再做下一台，可以单独取消，也可以取消这一批，每台开建前查实例所在盘的剩余空间，不够那一台失败（`precheck_failed`）；`title` 后面加序号（`T 1`、`T 2`…）；一台失败或取消不影响别的。`fps` 只接受 `fps_choices` 中的档位 |
| GET | `/api/instances/{i}/device-options` | | 仅 Next。返回 `device_profiles`（id、name、manufacturer、brand、model）与 `profile_available`。PATCH 实例的 `device_profile`（预设 ID 或 `default`）选择或恢复默认机型。需要 Google Play 镜像与 KernelSU，冷启动后生效。不改图形能力、应用、指纹或设备标识。已保存配置见 `config.device_profile`。 Windows 和 Linux Next 返回按机型 ID 索引的 `hardware_presets`，包含 `soc_manufacturer`、`soc_model`、`gl_vendor`、`gl_renderer`。PATCH 顶层可单独提交这四个字符串，省略保留原值，空串（或 `auto`）清除。非空值须以英文字母或数字开头，最多 63 个字符，可含内部空格和 `. _ ( ) + / -`。已设置的名称见 `config`，保存在实例 `modavd.toml` 的 `[guest]` 表。`opengl_available` 为 `true` 时，`graphics_backend` 现在可以改成 `opengl`；是 `false` 时省略。 |
| GET | `/api/host-gpus` | | `{"supported":bool,"devices":[{"key","name"}],"error"?:string}`。仅 Windows 的 `supported` 为 `true`；返回去重后的真实物理显卡，`key` 是保存到 `host_gpu` 的稳定键，`name` 仅供显示。首次探测有缓存。没找到显卡时 `devices` 为空，没有 `error`；探测失败时 `devices` 为空，`error` 是原因。非 Windows 返回 `supported:false`。 |
| PATCH | `/api/instances/{i}` | `{title?, device_profile?, soc_manufacturer?, soc_model?, gl_vendor?, gl_renderer?, memory_mb?, cpu?, fps?, show_window_fps?, resolution?, width?, height?, dpi?, orientation?: string, data_partition_gb?, data_disk_auto?: bool, diagnostics?: bool, sound?: string, app_keepalive?: bool, boss_key?: string, language?: string, time_zone?: string, next_translator?: string, next_installer?: string, graphics_backend?: string, host_gpu?: string, frame_generation?: string, frame_multiplier?, super_resolution?: string}` | `UpdateResult`；诊断和老板键立即生效，普通配置（包括 `sound` 和 `app_keepalive`）下次开机生效。`sound` 是 `always`（一直开启）、`window`（只在带窗口时开启，无头开机不带声卡；新实例默认）或 `off`（不开启）；老调用方的 `true` / `false` 照旧认，分别等于 `always` / `off`。结果的 `config.sound` 和 `applied.sound` 是这三个字符串之一。`data_partition_gb` 把数据盘改成指定大小（只能改大），`data_disk_auto: true` 改成自动扩盘，两个不能同时给。给了 `boss_key` 时多一个 `boss_key_taken`（bool）：新键当场试注册过，被别的程序占着是 `true`（见下「老板键和托盘」）。`fps` 与新建时使用同一规则。经典实例只有 15 / 30 / 60 三档：给了别的值不报错，落到往下最近的一档（1–14 取 15，高于 60 取 60），并在 `warnings` 里说明。 `show_window_fps` 是 PATCH 与 `config` 中的布尔字段，仅限 Next，默认关闭，需要兼容引擎，下次打开窗口时生效；`engine_caps.window_fps` 为 `false` 时（macOS）回 422 `unsupported`。统计 Android 主屏提交的帧，不是屏幕刷新率。首次统计前不显示；有过统计后，满一秒未提交新帧则显示 0FPS。`frame_generation`（`off`、`fsr`、`xess`、`dlss`）、`frame_multiplier`（2–6）和 `super_resolution`（`off`、`1080p`、`1440p`、`2160p`）是测试功能，见下「补帧和超分辨率」。`next_translator` 是 `auto`、`google` 或 `digitalis`，仅限 Windows 和 Linux 新引擎的 Google Play 实例，下次冷启动生效。`config.next_translator` 是当前的选择。`next_installer` 是 `auto`、`installerx` 或 `stock`，仅限 Windows 新引擎的 Google Play 实例（其他实例回 422 `unsupported`），下次冷启动生效，`config.next_installer` 是当前的选择；`installer` 是上次冷启动实际用的应用安装器：`actual`（`installerx`、`stock` 或 `unknown`）、`version`、`reason`（没用上所选安装器的原因）、`detail`，`failed` 为 `true`（InstallerX 在这台实例上失败过）或 `reason` 为 `module_disabled`（模块在 KernelSU 里被停用）时，再次提交 `next_installer: "installerx"` 才会重试。`graphics_backend` 是 `vulkan`（默认）或 `opengl`：安卓应用的 OpenGL ES 画面交给电脑的哪种图形接口，下次冷启动生效，保存在实例 `modavd.toml` 的 `[emulator]` 表。只有 Linux 上用硬件渲染的 Google Play 实例能选，其他实例没有 `config.graphics_backend`，改它回 422 `unsupported`。`opengl` 会加载 KernelSU，允许客体 `adb shell` 使用 root；此时保留 `gl_vendor`、`gl_renderer`，但不应用。`host_gpu` 仅支持 Windows：`auto`（默认）沿用宿主环境，显式值是 `/api/host-gpus` 返回的稳定键，保存在实例 `modavd.toml` 的 `[emulator]` 表，下次冷启动生效；`config.host_gpu` 在非自动时返回该键。已保存的键不在当前列表时保留，启动时按自动选择并在 `warnings` 说明。仅 Windows 返回上次冷启动的 `translator`，包括`actual`（`google`、`digitalis`、`execution_bridge` 或 `unknown`）、`version`、`fallback`、`reason`、`detail`。 |
| GET | `/api/instances/{i}/diagnostics/preview` | | `{"index","files","bytes"}`：关闭诊断时预计清理的份数、字节，不改配置、不删文件 |
| GET | `/api/instances/{i}/layer-fps` | 无参数，无请求体 | 对单个前台 SurfaceView 采样一次，约 3 秒。返回 `display_hz`（当前虚拟屏）、`render_hz`（系统渲染调度）、`sf_period_hz`（SurfaceFlinger 报告的周期折算）、`presented`（新增呈现时间戳数）、`seconds`（完整采样时长）、`present_fps`（前两者之商）、`fps_low` 与 `fps_high`（计入两端查询耗时与时钟精度的范围）、`intervals` 和 `p95_ms`（新增呈现之间的间隔数及第 95 百分位毫秒数）。无法确认图层或读数不完整时返回 422。该读数无法确定游戏逻辑更新次数。 |
| DELETE | `/api/instances/{i}?confirm=1` | 不带 `confirm=1` 回 400 `usage`。Windows 继续删除时按[引擎](#引擎)一节加上 `resume_storage` | `DeleteResult`。继续删除会重新核对登记，不会改为删除普通实例 |
| POST | `/api/instances/{i}/forget-storage` | `{"confirm_forget_storage":true}`，必须单独确认，`?confirm=1` 无效 | 200 `{"index":i}`。仅限 Windows 新引擎，只移除存放位置不可用的外部实例的本地登记，释放编号，保留外部文件。未确认回 400 `usage`，实例正在使用回 409 `busy`，存放位置已恢复或无法核对本地登记回 422 `not_ready` |
| POST | `/api/instances/{i}/start` | `{launch?: string, game?: bool, headless?: bool}` | 202 `Job`：默认带窗口开机；`headless: true` 以无头方式开机，不显示窗口（同 `modavd start <i> --headless`，不能和 `game` 一起用，返回 422）。Linux 上没有显示服务时一律无头；macOS 上没有绑定独立窗口、或它没通过签名校验时也无头开机，不报错。实例要先装执行桥时，装桥这几次准备用的开机都无头，装好后正常关机，最后一次带窗口开机（同 `modavd start <i> --window`）；实例已经以无头方式在运行时，任务失败，code 是 `busy`（运行中不切换）。`launch`（`<包名>` 或 `<包名>/<Activity>`，同 `modavd start --launch`）让实例开好后再打开这个应用，并等它到前台（最多 30 秒）；名字格式不对（包括显式给空串）是 400 `invalid_argument`、不建任务，不给这个字段或给 `null` 就不打开应用；应用打不开不算任务失败：`StartResult` 里有 `app`（`{package, component, ok, state?, seconds, code?, message?, advice?, output?}`，`state` 只在 `ok` 时有：`launched` / `resumed` / `already-running`，含义同 `modavd start --launch`；`code` 是 `app_not_installed`、`app_launch_failed` 或 `timeout`），任务的警告里也会写。`ModAVD.exe --start` 在管理器已运行时就是把这个请求发给它。传 `game: true` 时需同时给出 `launch` 且 `/api/info` 声明支持 `game_sessions`。缺少目标返回 400，宿主不支持时返回 422。应用成功到达前台后，`result.game.window` 为 `drawn`、`timeout` 或 `unavailable`，启动或等待窗口期间中断时，`result.game.interrupted` 为 `true`，`result.game.end` 为 `stopped`、`rebooted` 或 `canceled`。在打开应用时中断，`app.code` 可能为 `launch_failed` 或 `canceled`。仅 Linux x86_64 的 X11 或 XWayland 会话可用，窗口失败时不启动应用。任务不等游戏退出。 |
| POST | `/api/instances/{i}/stop` | `{force?: bool, cancel_create?: bool, grace?: bool}` | 202 `Job`；新建中默认 busy，显式 `cancel_create: true` 才取消；`force` 只管是否跳过 Android 正常关机。`grace: true` 先等 3 秒再关机，这时进度的 `step` 是 `grace`，取消这个任务就不关了。被取消的新建在结果里标记 `interrupted_create: true`。`system_crashed: true` 表示关机途中安卓的系统进程崩溃了，数据盘已正常关闭 |
| GET | `/api/game-sources` | 可选查询参数 `target`（要导入到的实例编号） | 本机 MuMu 和雷电实例的类型 `kind`、编号、名称和运行状态。`target` 是新引擎实例时，还列出本根的经典实例（`kind` 为 `modavd`）；目标是经典实例或不给 `target` 时不列。MuMu 还返回产品名 `edition` 和安装标识 `installation`；同一个安装的标识和按键方案 `vendor-sources` 列出的安装 `id`（即 `sourceInstall`）相同。读不出的安装返回一行 `index` 为 -1、带 `error` 的记录，可能另有 `output`（原始诊断信息） |
| POST | `/api/game-sources/pick` | `{}`，不接受路径 | 在 Windows 打开安装目录选择窗口。取消返回 `[]`，成功只返回所选安装的实例，字段同上。当前管理器会话按安装标识记住目录，后续 GET 列表合并去重，浏览、估算和导入沿用该标识 |
| POST | `/api/game-sources/adb` | `{port: number}`，仅限 Windows 本机调试端口 | 仅连接 `127.0.0.1`，拒绝 5037、管理器服务和实例保留端口。成功返回一条 `kind=adb` 的来源，`index` 是端口。浏览、估算和导入必须传 `player=adb`、`source=index` 及本次返回的 `installation`。标识绑定端口和本次安卓启动，设备重启后须重新连接。不会启动来源。 |
| POST | `/api/game-sources/browse` | `player`（`mumu`、`ldplayer`、`adb` 或本机的 `modavd`）、源编号 `source`，`installation`（`adb` 必填，其他来源可选）、可选的 `package`、`path`；`modavd` 源必须带 `target`（要导入到的实例编号） | 关机的 MuMu 和雷电优先从磁盘读取应用列表，无法离线列出应用时自动开机并连接 ADB；`modavd` 源只在 `target` 是新引擎实例时才启动，否则在启动前就回错。厂商来源省略 `installation` 时选择第一个找到的安装。默认返回第三方包名；应用列表加 `names: true` 时，MuMu、雷电和 ADB 直连也返回含 `package` 和可选 `name` 的对象，离线时从 `base.apk` 读取应用名，优先使用管理器语言，其次使用默认名称。在线时按源设备语言读取桌面入口或应用名。单个应用取不到名称时省略 `name`，界面显示包名，不会为此开机。指定包名时返回公开数据目录下一级的 `name`、`directory`。`modavd` 源返回的每个应用（`package`、`name`、`apk_bytes`、`resource_bytes`……）还带 `estimate_seconds`：只导这一个应用大约要多少秒，按现在两台实例开没开、这个根上次导入量到的速度算，用的是已经量到的大小，不重新扫描；没有上次的速度就按默认的 40 MiB/s。 |
| POST | `/api/game-sources/browse/end` | `player`、源编号 `source`，`installation`（`adb` 必填，其他来源可选） | 结束本页对所选来源的浏览。对于 MuMu 和雷电，最后一个页面结束浏览或闲置 10 分钟，且所有请求都完成后，管理器才尝试关闭临时启动的实例。用户原先开着的实例保持运行。返回 `{}`。 |
| POST | `/api/game-sources/estimate` | `player`（`modavd`、`mumu`、`ldplayer` 或 `adb`）、源编号 `source`，`installation`（`adb` 必填，其他来源可选）；`games`（要导的应用）。`modavd` 源还要 `target`（要导入到的新引擎实例编号），每个应用带 `package` 和列表给的 `apk_bytes`、`resource_bytes`（列表里的整行原样传回也行）；MuMu、雷电和 ADB 直连源不用 `target`，每个应用带 `package` 和勾选的资源路径 `data`（和 `import-game` 的 `data` 一样，可以不给，只导安装包和 OBB） | `{"seconds","bytes","speed","speed_from"}`：导入这些应用大约要多少秒（`seconds`，向上取整）、总字节数、算时用的速度（字节/秒）和它的来源（`last`：这个根上次从这一类来源导入量到的；`default`：没有，按默认的 40 MiB/s）。用时 = 字节 / 速度 + 固定部分：没开着的实例各加开机时间（源 20 秒、目标 15 秒，只有 `modavd` 源会这样），每个应用装安装包 30 秒，这次导入要关的实例各加关机时间（源 7 秒、目标 3 秒，同样只有 `modavd` 源）；目标里有相同的安装包会沿用，开始前不知道，按都要装算。`modavd` 源不启动实例、不扫描来源，源或目标导不了和 `browse` 一样直接回错误。MuMu、雷电和 ADB 直连源要在源上量所选内容的大小（和导入开始时量大小的是同一段代码，可能要几十秒；请求被放弃或超过 2 分钟就停）：MuMu 和雷电也可以从关机的磁盘读取，来源未就绪时回 422 `not_ready`，测量时掉线可能返回读取错误，不会启动它；量到的大小记下 10 分钟，只给估算自己用（同一选择短时间内再问一次不重复量，勾选变了就重量），`import-game` 开始时一定重新量，不用估算量过的。 |
| POST | `/api/instances/{i}/import-game` | `player`、`source`、`installation`（`adb` 必填，其他来源可选）、`games`（每项含 `package`、可选的相对资源路径数组 `data` 和可选的布尔值 `overwrite`，默认 `false`） | 202 `Job`，目标为开机的实例。结果按游戏列出 `package`、`apk_bytes`、`resource_bytes`。离线读取或 ADB 直连传输中跳过了不可读文件、符号链接或特殊文件时，`skipped_files` 返回其数量。公开数据原样复制，不检查或转换游戏内部格式。进度见下「Job」：开始搬之前有一条 `step` 为 `estimate` 的、带 `estimate`（预计用时，秒）；搬字节时（`copy`）带 `speed`（字节/秒）和 `remaining`（整个导入还剩多少秒），这一条的 `message` 末尾也带「，剩余约 N 分钟」（「操作记录」展开后显示 `message`）；装安装包（`install`）和开机、关机这些不搬字节的阶段不带。MuMu、雷电和 ADB 直连来源也一样：开始搬以前先把所有应用的大小量完（估算量过的不用，一定重新量），打出整个导入的预计用时（`estimate` 那一条），进行中的剩余时间和进度条（`done` / `total`）按整个批量算。导入完成后，这次量到的速度记进根目录的 `mas-avd.json`（`importSpeed`），下一次预计用时用它；失败、取消或太小的导入不更新。 |
| POST | `/api/instances/{i}/install` | `multipart/form-data`，文件字段 `apk` | 202 `Job`。服务端存到根目录的 `downloads\upload-*`，任务结束删掉；开始前检查所在磁盘的剩余空间，不够回 `precheck_failed`。没传完或被拒绝时，先读完页面还在发的内容再回错误 |
| POST | `/api/instances/{i}/install/pick` | `{}`，仅限 Windows | 在这台电脑上打开系统的文件选择框，选中的 APK 直接从原位置安装，不复制。选好后回 202 `Job`（和 `install` 相同），取消回 200 `{}`。请求不能带路径；已经开着一个选择框时回 409 `busy` |
| POST | `/api/instances/{i}/install-new/{package}` | `multipart/form-data`, `apk` | 要求 `/api/info` 的 `install_new_package: true`。与 `install` 同样上传单个 APK，返回 202 `Job`。路径中的 `package` 必须是完整包名。主机和安卓均核对包名，拒绝覆盖。失败时 `error.details.reason` 可为 `package_mismatch` 或 `package_already_installed`。不支持或失败时不要退回普通安装。 |
| GET | `/api/instances/{i}/disk` | | `DiskDetailsResult`：数据盘的大小与稀疏属性（覆盖层和后备盘的逻辑大小、宿主占用、稀疏）。共享时 `backing` 指向实际只读盘 `data.qcow2`。若无法确认共享引用，省略 `backing` 并返回 `warnings`。读取文件头、共享元数据和宿主文件属性，不拿实例启动锁，也不运行 `qemu-img check`，所以看详情不会挡住开机；打开实例页的详情时才读，列表轮询不调用。关机后用 `modavd disk <i> info` 查看已分配空间，共享盘省略 `reclaimable_bytes` |
| POST | `/api/instances/{i}/disk-compact` | `{}` | 202 `Job`（`kind` 是 `disk-compact`）：整理已关机实例的数据盘文件；预估收益不足时跳过重写；实例没关机时任务失败，code 是 `busy`；结果是 `DiskCompactResult` |
| POST | `/api/instances/{i}/disk-reclaim` | `{yes?: bool}` | 202 `Job`（`kind` 是 `disk-reclaim`）：一次做完手动整理。实例关着就后台无头开机、回收并等客体回收做完、正常关机、整理，保持关机；实例开着时要 `yes: true` 才关机，做完按原来的方式（带窗口或无头）开回来，不带就任务失败，code 是 `busy`。整理失败或不被支持时也会先开回来，任务仍以失败结束。引擎不支持回收时任务以 `unsupported` 失败，不开机。等回收最多 5 分钟，到点照常整理，结果里标没确认完成。开机没有 root 时（新引擎 Play 实例关了 KernelSU）不回收：关着的直接整理，开着的不回收、关机整理后再开回来，结果的 `reclaim_skipped` 和 `reclaim_message` 写明原因。结果是 `DiskReclaimResult` |
| POST | `/api/instances/{i}/export` | `{path: string}` | 202 `Job`（`export-instance`，任务挂在源实例上）：导出已关机的实例，路径是本机新的 `.modavd` 文件，不覆盖已有文件。 |
| POST | `/api/instances/import` | `{path: string, title?: string}` | 202 `Job`（`import-instance`，`index: -1`）：从本机备份导入为一台新实例，不接管或覆盖已有实例。`title` 留空且重名时自动加上数字。复制数据和重建磁盘时的 `progress.step` 分别为 `archive` 和 `archive_rebuild`。 |
| POST | `/api/instances/{i}/clone` | `{title?: string, storage_dir?: string, shared?: bool}` | 202 `Job`（`kind` 为 `clone`，挂在源实例上）。关机后复制，默认生成完整副本。`shared: true` 让源和副本各自写入独立层，共用只读数据盘。共享复制时，若源实例不在默认目录或指定了非空 `storage_dir`，任务以 `unsupported` 失败。运行中返回 `busy`，空间不足返回 `precheck_failed`。取消时尝试清理未完成的副本。登记副本失败时源盘可能已切换为共享。结果 `CloneResult` 包含 `source`、`instance`、`copied_bytes` 和可选的 `shared`。 |
| POST | `/api/instances/{i}/resume` | `{}` | 202 `Job`（`kind` 是 `create`）：重做新建失败的那台的初始化 |
| GET | `/api/instances/{i}/app-root` | | 按需返回 `AppRootStatus`；不启动实例，不修改设置。无法确认管理应用是否安装时 `manager_installed` 为 `null`。 |
| POST | `/api/instances/{i}/app-root` | `{"enabled":true}` 或 `{"enabled":false}` | 202 `Job` （`app-root`），仅限新引擎 Google Play 实例，结果为 `AppRootStatus`。|
| POST | `/api/instances/{i}/playstore-install` | `{}` | 202 任务 `playstore-install`，返回 `PlayStoreResult`。经典引擎通过执行桥安装五个文件，藏起占位应用并冷启动，完成后恢复原来的开关机状态。组件缺失或损坏回 422 `not_ready`（`playstore_files_missing`），实例缺执行桥回 422 `not_ready`（`no_bridge`），arm64 客体回 422 `unsupported`（`unsupported_guest`），新建中回 409 `busy`，实例不存在回 404。失败后撤不干净时设置 `play_store_partial` |
| POST | `/api/instances/{i}/playstore-uninstall` | `{}` | 202 任务 `playstore-uninstall`，返回 `PlayStoreResult`。移除商店及其更新，冷启动后恢复占位应用。只装了一部分也能移除，无需 SDK 商店组件，不检查执行桥 |
| POST | `/api/instances/{i}/bridge-restore` | `{}` | 202 `Job`（`kind` 为 `bridge-restore`），实例须已关机。新引擎的 Google Play 实例安装过执行桥或装卸中断时，可冷启动恢复原厂转译入口，成功时 `StartResult.next_bridge_restored` 为 `true`，失败保留恢复标记，不使用系统覆盖层。经典引擎仅在 `InstanceInfo.bridge_recovery` 为 `true` 时可用：校验并还原更新前的系统覆盖层，带窗口冷启动，核对执行桥文件。成功返回 `StartResult`，失败保留备份供重试。开机错误的 `details.bridge_recovery` 为 `"true"` 时有待确认的更新，已有的 `reason` 保持不变。`InstanceInfo.bridge_retry` 为 `true` 时普通开机可重试。脚本中断会先还原备份，再更新一次。安装成功后因端口冲突等宿主原因或取消中断的冷启动只重试开机并核对新版本。 |
| POST | `/api/instances/{i}/gles32-on` | `{}` | 202 `Job`（`kind` 是 `gles32-on`）：实验功能，让实例把 `ro.opengles.version` 报成 196610（GLES 3.2），Google Play 就不会把清单里要求 GLES 3.2 的游戏判成不兼容（同 `modavd gles32 <i> on`）。只改报的版本，实际渲染仍是 3.1。在执行桥带来的可写系统镜像覆盖层里改 `/vendor/build.prop`，冷启动一次生效；关着的做完再关上，开着的照原来的方式开回来，要几分钟；冷启动后核对客体报的版本，对不上任务失败。结果是 `GLES32Result`。开始前先检查，不行立即回错误、不开任务：实例没有执行桥是 422 `not_ready`，`details.reason` 为 `gles32_no_bridge`；arm64 客体是 422 `unsupported`；新建中 409 `busy`；不存在 404。任务里客体脚本发现系统不可写也是 `not_ready` / `gles32_no_bridge`。开着时 `bridge <i> uninstall` 拒绝 |
| POST | `/api/instances/{i}/gles32-off` | `{}` | 202 `Job`（`kind` 是 `gles32-off`）：去掉上面写进去的行，冷启动后实例改回报 3.1（同 `gles32 <i> off`）；结果是 `GLES32Result`。检查同 `gles32-on` |
| GET | `/api/instances/{i}/playstore-gsfid` | | `{"index","decimal","hex"}`：开着的实例的 GSF ID（同 `modavd playstore <i> gsfid --json`；十进制是 GSF 记的，十六进制是同一个数，负数按补码），几秒钟。用来到 https://www.google.com/android/uncertified/ 登记。没开机（按最近的列表）或实例上有任务在跑是 409 `busy`；还没有 ID 是 422 `not_ready`，`details.reason` 为 `no_gsf_id`（开着网等一两分钟再试） |
| POST | `/api/instances/{i}/input` | `{type:"tap", x, y, layout?}` 或 `{type:"swipe", x, y, to_x, to_y, ms, layout?}`（坐标是实例画面上的像素），或 `{type:"key", key:"back"\|"home"\|"recents"}`。滑动的 `ms` 为正数（最多 5000）。Windows 放大预览操作时传已显示画面的 `X-Shot-Layout`。原有只传像素的接口保留。实时触摸用 `{type:"touch", layout, fingers:[{id, x, y}]}`：每次说明此刻按着的全部手指（最多 5 根，坐标是画面上的比例 0–1），新出现的按下，不在列表里的抬起，空列表全部抬起；按着不动时至少每秒重发一次，否则自动抬起。只用于 Windows 上的新引擎实例（`/api/info` 的 `live_touch`）。打字用 `{type:"typing", ops:[{text}、{back} 或 {key, times?}]}`：1 到 64 步，文字合计最多 2000 字，`back` 删掉光标前的若干 UTF-16 单位，`key` 是 `backspace`、`delete`、`enter`、`left`、`right`、`up`、`down`、`line_start`、`line_end`，`times` 最多 200；只用于没有窗口的新引擎实例。打完发 `{type:"typing_end"}`，让窗口可以使用输入法 | `{}`。传入的布局为空或已失效时回 409，不发送操作。打字时没有点中输入框回 409，`details.reason` 为 `no_field`；窗口占用输入法时为 `ime_in_use` |
| GET | `/api/instances/{i}/screenshot` | 可选查询参数 `after`，填上次返回的 `X-Shot-Frame`，实时取图的首次请求留空 | Windows 上共享内存的当前方向 `image/png` 和帧标识 `X-Shot-Frame`（可用时）。帧没变回 204，没开机回 409，共享内存不可用时报错。`Cache-Control: no-store`。读不到客体方向时，按本次开机最后读到的方向转，还没读到过就按实例设置的方向。macOS 仍使用 adb 截图。 |
| GET | `/api/instances/{i}/screenshot?format=rgba` | Windows 上放大的画面使用，可选 `after` 同上 | `application/octet-stream`，共享内存的 RGBA 像素，按原始行顺序发送。响应头 `X-Shot-Width`、`X-Shot-Height` 是原始像素尺寸，`X-Shot-Stride` 是每行字节数，`X-Shot-Rotation` 是逆时针旋转角度（0、90、180、270）。`X-Shot-Layout` 标识当前布局。方向待确认时，支持实时触摸的实例按最后知道的方向给出布局，只能用于 `touch`，用于 `tap`、`swipe` 会回 409；其他实例和应用正在转屏时为空。`X-Shot-Frame`（可用时）包括布局，传了非空 `after` 时，帧未变化或应用正在转屏都回 204，保留上一帧。未开机回 409，共享内存不可用时报错。 |
| GET | `/api/instances/{i}/screenshot?format=thumbnail` | Windows 实例卡片使用，`edge` 为目标长边像素数（1–1024），可选 `after` 同上 | PNG 保持原比例和当前方向，长边上限向上取整到 128 的倍数，小图保持原尺寸。帧标识包含尺寸档位，帧和档位均未变化时回 204。 |
| POST | `/api/instances/{i}/screenshot` | `{}` | `{file}`：把当前画面按原尺寸存成 PNG，放进当前用户的「图片」文件夹，`file` 是文件名，形如 `主号 2026-12-23 21-04-05.png`；重名时加序号，不覆盖。文件夹和文件名都不由页面给。没开机 409 `busy`，找不到「图片」文件夹 404 `not_found`，写不进去 500 `internal` |
| POST | `/api/instances/{i}/window` | `{}` | `{}`：把这台实例的模拟器窗口显示出来并放到最前。新引擎的实例在后台运行时，会先给它打开窗口，不用重启（同 `modavd window <i> show`）。没开机 409 `busy`，窗口没能出现（包括在后台运行的安卓 14 实例，以及 Linux 上没装窗口程序）422 `not_ready`，`engine_caps.window_show` 为 `false` 时 422 `unsupported`。Linux 只负责打开：已经有窗口时不会再开一个，也不能把它放到最前 |
| POST | `/api/instances/{i}/window/hide` | `{}` | `{}` 隐藏这台实例的现有窗口，保留连接和运行状态。用显示窗口接口恢复。没有窗口时不创建窗口。实例未开机返回 409 `busy`。Windows 的经典引擎和新引擎、启用 cgo 的 macOS 新引擎支持隐藏，Linux 返回 422 `unsupported`。先检查 `engine_caps.window_hide`。经典引擎可能省略能力表。 |
| DELETE | `/api/instances/{i}/window` | `{}` | `{}`：关闭这台实例的模拟器窗口，实例不关机，继续在后台运行（同 `modavd window <i> detach`）；本来就没有窗口的不变。仅新引擎，安卓 14 实例和 `engine_caps.window_detach` 为 `false` 时 422 `unsupported`；没开机 409 `busy` |
| GET | `/api/instances/{i}/log?kind=emulator\|logcat\|crash&lines=300` | | `text/plain; charset=utf-8`，最新那份日志的末尾，最多 1 MiB；没有回 404。`lines` 是 1–10000。`live_logcat_supported` 为 `true` 时，`logcat` 从运行中的实例现读，不写文件；`crash` 是安卓的崩溃记录，加上 Unity 自己写进普通日志的崩溃（标签 `CRASH`），没有崩溃时是空的。没开机时 `logcat` 给以前存下的，没有就和 `crash` 一样回 422 `not_ready`；尚未开机完成、读不到时也是 `not_ready`，超时回 504 `timeout`。字段不为 `true` 时，`crash` 回 400 `invalid_argument` |
| GET | `/api/instances/{i}/proxy` | | `ProxyView`，见下 |
| PUT | `/api/instances/{i}/proxy` | `{enabled?: bool, server?: string, apps?: [string]}` | `ProxyView`：给出的项换成新值，没给的不变；一项都没给回 400 `usage`。`server` 可以不写协议（探测出来）或写 `auto`（取这台电脑的代理设置）；第一次打开没给地址也按 `auto`。地址探测不到回 502 `proxy_unavailable`。实例开着就马上生效，几秒内回 |
| GET | `/api/instances/{i}/packages` | | `{"packages":[{"package","name","uid","system"}]}`：实例里装的第三方应用，加上装了的话「Google Play 服务」（`system: true`）；`name` 是认得的游戏的中文名和「Google Play 服务」，其余是 `""`。认得的游戏在前，然后按包名排。开着机时取客体并更新最近名单，没开机时返回最近一次名单；从没记过且没开机回 409 `busy`。使用上次保存的名单时会带 `cached: true`。游戏选择器会过滤系统应用。 |
| GET | `/api/instances/{i}/apps` | `?fresh=1`（可选） | `{"apps":[{"package","name","system","icon"?}],"at","reading"}`：实例里有桌面入口的应用（用户 0），第三方的和系统的都有，不含 ModAVD 自带的桌面、输入法和应用安装器。`name` 跟随安卓的语言，没有名字时是包名；`system` 是系统应用；`icon` 是图标图片的 SHA-256，取不到图标时没有这个字段。第三方在前、系统在后，各自按名字排。总是立即返回存着的名单，没开机也一样；从没取过时 `apps` 是 `[]`、`at` 是 `""`，否则 `at` 是取的时间（RFC 3339）。管理器在开机任务、装 APK、导入游戏做完后在后台取一次；实例开着而这次开机还没取过时（例如命令行开的机），这个请求也会触发一次。在安卓里安装或卸载的应用不会自动进名单：带 `fresh=1` 时，开着的实例在后台重新取一次（同一台正在取，或 3 秒内取过的不重复取），返回的仍是存着的名单。`reading` 为 `true` 表示后台正在取，返回的名单可能还是旧的；取完（名单没变、没取到也算）发 `apps` 事件。名单变了也发 `apps` 事件。取不到时保留旧的，不影响任务结果。实例不存在回 404。 |
| POST | `/api/instances/{i}/launch` | `{app: "<包名>[/<Activity>]"}` | `{"instance", "app"}`：在开着的实例里打开应用，等它到前台（最多 30 秒）才返回，同 `modavd launch`；`app` 和 `StartResult` 的 `app` 一样，应用打不开也是 200，看 `app.ok`。只打开应用：不开机，不重做开机后的设置，也不改变窗口（无头的照样无头）。不建任务，请求断开就不再等。`app.code` 是 `app_not_installed` 时，在后台重新取一次应用名单。名字不对回 400 `invalid_argument`；实例没开机回 422 `unsupported`；正在开机、关机或有别的任务回 409 `busy` |
| POST | `/api/instances/{i}/shortcut` | `{app: "<包名>"}` | `{"name"}`：在运行管理器的电脑的桌面上建一个打开这个应用的快捷方式，`name` 是文件名（不含 `.lnk`）。目标是正在运行的管理器程序，参数为 `--root <根目录> --start <i> --launch <包名>`，图标是应用图标（`.ico` 存在根目录的 `app-icons` 里），没有图标时用管理器的图标。文件名为「应用名 - 实例名」；同名文件若目标程序路径（不分大小写）和全部参数都与这次一致则覆盖，否则保留并加序号。应用要在这台实例存着的名单里（见 `GET …/apps`），实例不必开机；不在名单里回 404 `not_found`，名字不对回 400 `invalid_argument`。仅 Windows（`Info.desktop_shortcut` 为 `true`），其他平台回 422 `unsupported`。手机访问的端口没有这个接口 |
| GET | `/api/app-icons/{hash}` | | `image/png`，144×144。`hash` 取自上面的 `icon`（64 位小写十六进制），其余一律 404。内容由地址决定，`Cache-Control: private, max-age=31536000, immutable`。自适应图标是铺满的方图，圆角由页面裁 |
| GET | `/api/proxy/suggest` | | `{"server","notes","auth_dropped"}`：这台电脑的代理设置（同 `modavd proxy --server auto`），换成实例里看到的地址，设置没说是 SOCKS5 时探测协议；`notes` 说取自哪里。`auth_dropped` 为 `true` 表示设置里有账号密码，`server` 不带它们（按应用走代理不支持要认证的代理）。没设代理回 502 `proxy_unavailable` |
| POST | `/api/proxy/probe` | `{server}` | `{"server","host_addr","kind","udp","udp_error","notes"}`：在这台电脑上探测这个地址：是 SOCKS5 还是 HTTP 代理，SOCKS5 再经它发一个 DNS 查询试 UDP。`server` 换成实例里看到的地址（`127.0.0.1`、`localhost` 记成 `10.0.2.2`），协议换成探测到的，`notes` 说改了什么。连不上回 502 `proxy_unavailable`；SOCKS5 代理要账号密码时带 `details.reason` = `proxy_auth`（上一行和 PUT 探测时同样） |
| POST | `/api/open` | `{what: "root"\|"logs"\|"instance"\|"pictures"\|"downloads"\|"collect-info"\|"homepage"\|"uncertified"\|"windows-features"\|"firewall"\|"module-source", index?, job?}` | `{}`，用系统文件管理器打开目录。Linux x64 需要桌面环境和 `xdg-open`，缺少时返回 `unsupported`。`pictures` 是当前用户的「图片」文件夹，截图存在那里。`downloads` 是「下载」文件夹，页面导出的按键方案和宏由窗口存在那里，找不到时 404 `not_found`。`homepage` 用默认浏览器打开固定的项目主页，`uncertified` 同样打开固定的 Google 设备登记页面，能打开目录的平台都支持。`windows-features` 打开 Windows 自带的「启用或关闭 Windows 功能」，`firewall` 打开 Windows 防火墙允许的应用列表，`module-source` 用默认浏览器打开固定的远程访问模块源码仓库，参数固定在后端（只在 Windows 上，其他平台返回 `unsupported`）。`collect-info` 按已完成的收集问题信息任务 `job` 打开问题包所在目录。请求不能指定路径或网址 |
| GET | `/api/components` | 可选查询参数 `engine` | `{"root","components":[…],"play_store":PlayStoreStatus}`：组件状态；`components` 最后一项是可选的 Google Play 商店的概要（`id` 为 `play-store`，`optional: true`，五个文件都在就是 `installed`），`play_store` 是它的细节，见下。`id` 为 `installer` 的一项只说明整包里有没有 InstallerX 的安装包，哪台实例在用看 `InstanceInfo.installer`。`engine=next` 时 `components` 换为新引擎的组件表，`play_store` 是新引擎系统镜像自带商店的状态（多一个 `engine: "next"`，见下「引擎」）；不带参数时和以前完全一样 |
| GET | `/api/components/legacy` | | `{"root","blocked","instances":[…],"items":[…],"bytes"}`：0.51 预览版留下的旧组件（Android 17 调试版系统镜像和 `playstore-next`）。`blocked` 为 true 时 `instances` 是还在用调试版镜像的实例编号，`items` 为空、不列。`items` 每项 `{"id","name","path","bytes"}`：`id` 为 `system-image` 或 `play-store`，`path` 相对根目录，`bytes` 是目录里普通文件的实际大小（不跟随链接），`bytes` 是合计 |
| POST | `/api/components/prune-legacy` | `{"ids":[…]}` | `{"root","removed":[…],"removed_bytes"}`：只直接删除确认过且当前仍可清理的交集，不进回收站。`ids` 必须非空、不重复且限于 `system-image`、`play-store`，否则回 400 `invalid_argument`。新出现且未确认的项保留。还有实例使用时回 422 `not_ready`；引用状态不明、目录被重定向或身份变化时拒绝清理。逐项清理中途失败时，`error.details.removed_components` 是已删完的 ID（逗号分隔，可能为空），`failed_component` 是失败的 ID。无论成败都要重新获取清单。 |
| GET | `/api/components/license` | `?source=auto\|googledownloads_cn\|tencent\|google\|custom&mirror_urls=…`（可重复；不带时用保存的下载源） | `{"license":"全文","license_source":"镜像来源","license_sha256":"全文的 SHA-256"}`：从这个下载源取的许可协议，和补全时取的是同一份；不下载组件 |
| GET | `/api/components/source` | | 当前组件下载源：`source` 为 `auto`、内置镜像 ID 或 `custom`，以及 `mirror_urls`、`configured` |
| PUT | `/api/components/source` | `{"source":"auto"\|"googledownloads_cn"\|"tencent"\|"google"\|"custom", "mirror_urls":[...]}` | 保存当前用户的组件下载源；自定义地址只接受 HTTP(S) 目录 |
| POST | `/api/components/fetch` | `{"accept_license":true, "license_sha256":"…", "source"?:..., "mirror_urls"?:[...], "engine"?: "next"}`（`accept_license` 必须明确为 `true`；`license_sha256` 是看过的那份许可协议的，取自上面的接口，同一个下载源） | 202 `Job`（`kind` 是 `components`，根任务，`index` 为 `-1`）。不带 `source` / `mirror_urls` 时用保存的下载源。后台取到的许可协议和 `license_sha256` 对不上时，任务以 `components_rejected` 失败，什么也不下。只补全新引擎的组件（Android 17 Play，约 2.2 GB）。支持 Windows 和原生构建的 Apple Silicon macOS；`capabilities.components_fetch` 为 `false` 时（Linux 要自己准备 SDK）任务以 `unsupported` 失败。省略引擎时就是 `next`。`engine` 为 `classic` 回 400 `usage`（不再支持新建安卓 14 实例，已有的照常能用）；`"play_store": true` 也回 400 `usage`（安卓 14 镜像和商店组件不再提供下载，已有的组件照常能用，也可以用 `import-playstore` 导入） |
| POST | `/api/components/import-playstore` | `multipart/form-data`，文件字段 `file`，每个文件一个（1–8 个）：Google 官方的 Google Play 版镜像压缩包 `x86_64-34_r14.zip`，或者那五个文件本身（文件名都不限） | 202 `Job`（`kind` 是 `playstore-import`，根任务，`index` 为 `-1`）：「组件」里的「选择文件…」。不下载、不问许可协议。服务端把上传存到临时文件夹，任务结束删掉；任务按大小认出每个文件，压缩包核对 Google 仓库清单的大小和 SHA-1，五个文件各自核对写死的大小和 SHA-256；结果是 `PlayStoreImportResult`。上传本身不对时立即回 400：不是 multipart 是 `usage`，没有 `file` 字段是 `usage`，空文件、超过 8 个、单个比压缩包还大是 `invalid_argument`。文件被拒收时任务以 `components_rejected` 失败，什么也不改，`details.reason`：`unknown_file`（大小既不是压缩包也不是五个文件之一）、`mismatch`（大小对上了、哈希对不上）、`incomplete`（只给了一部分，根目录里又没有其余的）；另一个补全或导入在跑是 409 `busy`；空间不够 422 `precheck_failed` |
| POST | `/api/windows/arrange` | | `{count}`，按实例编号平铺当前虚拟桌面上可见、未最小化的模拟器主窗口。每个显示器独立排列，同屏两窗采用单行布局时在工作区顶部对齐；`count` 是已提交移动的窗口数。仅 Windows 支持，其他平台返回 422 `unsupported` |
| GET | `/api/diag/recent-instances` | | `{instances: [...]}`：列出本目录最近七天有开机日志或开机失败现场的实例编号 |
| POST | `/api/diag/collect` | `{instances?, out_dir?, stage_dir?, keep_stage?, bug_report?}` | 省略 `instances` 收集全部实例，空数组只收宿主公共信息，整数数组指定实例编号；只有 `/api/info` 的 `bug_report_supported` 为 `true`（目前仅 Windows）时才可设 `bug_report: true`，对所选运行中实例附带完整系统报告（较大，含更多隐私，只放进 crash 文件夹）。不支持的宿主在创建任务前返回 422 `unsupported`；省略或设为 `false` 仍可正常导出普通问题包。202 `Job`（`kind` 是 `collect-info`，根任务，`index` 为 `-1`） |
| GET | `/api/diag/report-config` | | `{"text":"…"}` |
| GET | `/api/boss-keys` | | `{"supported","taken"}`：`supported` 是这个管理器有老板键（Windows，托盘图标放成了）；`taken` 是已知被别的程序占着的键（注册或试注册没成），没有是 `[]` |
| POST | `/api/boss-keys/check` | `{key}` | `{"key","taken"}`：`key` 是存下来的写法（`"Ctrl+Alt+Shift+1"`；`""`、`"none"` 是不要，回 `""`），`taken` 是现在试注册（注册上马上注销）没成；这个管理器自己为别的实例注册着的不算。键写得不对 400 `invalid_argument`，没有老板键 422 `unsupported` |
| GET | `/api/check?refresh=1` | `refresh` 可省略 | `CheckResult`（要几秒：硬件加速检查和 Vulkan 探测） |
| GET | `/api/jobs` | | `{"jobs":[Job]}`，新的在前，通常最多 50 个；保留运行中任务和未结束批次的全部成员 |
| GET | `/api/jobs/{id}` | | `Job` |
| POST | `/api/jobs/{id}/cancel` | | `Job`。整包更新在准备期间收到取消请求后，清理结束前 `state` 仍为 `running`，`progress.step` 为 `canceling`。请等任务结束后再发起其他根任务。 |
| GET | `/api/create-batches/{id}` | | `CreateBatch` |
| POST | `/api/create-batches/{id}/cancel` | | 200 `CreateBatch`，取消该批未完成的任务 |
| GET | `/api/events` | | `text/event-stream`，见下 |
| GET | `/api/update` | | `UpdateView`，见下（不联网） |
| POST | `/api/update/check` | `{}` | `UpdateView`：查最新版本：同时问 Mirror 酱（不带 CDK）和 GitHub，以 Mirror 酱为准，它查不到时用 GitHub 的；检查进行中回 409 `busy` |
| POST | `/api/update/settings` | `{source?: "github"\|"mirrorchyan", cdk?: string, github_token?: string, proxy?: string, github_mirror?: string}` 或 `{channel: "stable"\|"beta"}` | `UpdateView`。更新通道是根目录的设置，要单独提交，和其他几项放在一起回 400 `usage`。省略凭据、代理或镜像时保留原值。传 `""` 时，凭据会被清除，代理或镜像会恢复自动模式。CDK 和 token 加密保存，只返回是否已保存和末四位 |
| POST | `/api/update/handoff/take` | `{id}` | 200 本次交接的 `HandoffResult`，全管理器只领取一次；已领走或 ID 不匹配是 `null` |
| POST | `/api/update/handoff/receive` | `{id}` | 200 `{received}`，供重开启动把本次交接结果转交给已运行的管理器 |
| POST | `/api/update/apply` | `{confirmed?, package_id?}` | 202 `Job`（`kind` 是 `update`，根任务，`index` 为 `-1`）：更新这个根目录，见下「更新」；结果是 `{handoff, version, stopped, message}` |

`CloneResult.shared` 仅在共享复制时返回。`copied_bytes` 为复制阶段统计的字节数，可能包含宿主文件系统复用的区间，不能据此推算实际新增占用。`object` 是共享盘的稳定标识。快速复制已知来源时无需先读全盘。按需建立索引后，`content_id` 给出逻辑块索引的 SHA-256，`index_created` 表示本次建立索引。`virtual_bytes` 为虚拟容量，`before_bytes`、`overlay_bytes` 为源实例转换前后写入层的分配字节数。`image_bytes` 和 `index_bytes` 是只读盘和索引（含元数据）的分配字节数，同一标识只计一次。可选的 `new_object` 表示本次新建了共享盘，`matched_bytes` 为命中的同位置非零块字节数，`verified` 仅在执行完整校验时为真。`copied_bytes` 不含共享盘的创建成本。

共享期间暂停自动扩容。客户端检测到 `data_space.shared_object` 非空或 `shared_bytes > 0` 时，禁用容量修改、整理、释放空间和导出，并提示用户关机后运行 `modavd disk <i> detach`。引擎能力字段仍表示引擎本身的支持范围。

本机 `modavd` 浏览或导入结果可能带 `skipped_dirs`：源端 ADB 无权读取的资源目录，路径相对于 `/sdcard/Android`。浏览时这是普通权限读不了的目录，不计入 `resource_bytes`；导入时会改用游戏自己的身份再读一次，仍读不了的才不复制。导入结果里的 `skipped_dirs` 才是实际跳过的目录；其余内容搬完时显示部分导入，并列出这些目录，不算导入失败。

`{i}` 是实例编号（0–9，5 除外）。

- JSON 请求体：不认识的字段回 400 `usage`（拼错的字段名页面能直接看到）；空请求体等于全用默认值；PATCH 一个字段都没给回 400 `usage`。
- 截图、输入、列应用、取 GSF ID 遇到实例没开机：409，code 是 `busy`。
- `InstanceInfo.busy` 为 `stopping` 时，`closing_itself: true` 表示没有 modavd 在关它（没人拿着关机锁），只是客体查不到、又没有开机在做：关了窗口、安卓里关机，或者模拟器卡住了（卡死不再让它崩掉以后，卡多久就一直这样，ModAVD/ModAVD#352）。页面这时「强制关机」照样能点；有 modavd 在关（这个管理器、命令行或别的进程）时没有这个字段，「强制关机」是灰的。
- `InstanceInfo.adb_unavailable: true` 表示安卓已开机并在运行，但 adb 连不上（被拒、掉线或没有登记）。这时 `status`、`booted` 照样是 `online`、`true`：截图和实时触摸（`type:"touch"`）可以用，画面保持最后读到的方向；窗口照常显示，能不能点看引擎版本。`tap`、`swipe`、`launch`、安装 APK、按键、列应用这类走 adb 的请求会失败。adb 正常时没有这个字段。只有 Windows 上 Google Play 镜像、数据不加密并开着 `next_control` 的新引擎实例会有，其他实例 adb 连不上时照旧按 `closing_itself` 那条报。需要用 adb 的程序在 `status` 是 `online` 时再看一眼这个字段。这时按应用代理无法确认：还没确认过的，`setup_unfinished` 是 `tune`，`proxy` 事件里也没有这个实例。从安卓的电源菜单关机时，状态通常晚几秒（最多约 8 秒）才变成正在关机。
- `InstanceInfo` 带 `diagnostics: bool`，开启时带 `diagnostics_since`。PATCH 修改诊断时，`UpdateResult` 带 `diagnostics_cleanup: {files, bytes}`，只报实际删除量。关闭预览包含重新加入普通实例共享的 512 MiB 日志池后需淘汰的其它普通实例旧日志；活跃文件不在预览和删除范围内。预览和提交之间现场可能变化，页面以提交结果为准。关闭部分失败时开关已保存为关，再次提交 `diagnostics: false` 会继续清理和客体恢复。
- 诊断设置成功但宿主 logcat 由外部程序采集时，`UpdateResult.warnings` 说明未接管；不结束外部进程，也不等待它切换后才返回。前端显示该提示。
- 电脑检查查的是这台电脑和这个根目录，所有实例共用一份结果，不查内存（模拟器分不到内存时开机报 `insufficient_memory`）。结果会缓存，`refresh=1` 重新执行硬件加速和图形检查。`ready` 是根目录的开机概况，不保证某一台实例可启动；CLI 的 `modavd check --json` 同样使用这份结果。各平台新建的都是 Android 17，`components` 列新引擎的行（`platform-tools`、`emulator`、`system-image`，这个 `system-image` 是 Android 17 的镜像），Windows 的根目录里有经典实例时多一行 Android 14 镜像 `classic-system-image`（缺了写「安卓 14 镜像缺失，已不再提供下载」，不给下载建议）。`system_image` 是 `{choice: false, satisfied_by: [...], images: [{kind, name, installed}, …]}`，`images` 逐一列出这些镜像行，`satisfied_by` 是装着的那些（`next` = Android 17，`classic` = Android 14）。哪些行必需由实例决定：有新引擎实例，或还没有实例（要能新建）时，Android 17 的行必需，缺了 `ready` 为 `false`；只有经典实例时，必需的是经典组件（Android 14 镜像等），齐全就 `ready` 为 `true`，缺 Android 17 的部分只作为一个 `new-instance` 检查项（`ok: false`、`blocking: false`），页面照常显示可以开机，把提示列在下面，不红闪，`modavd check` 的退出码也不变；经典和新引擎实例都有时，两边的组件仍分开检查；任一引擎能开机，`ready` 就为 `true`，另一边的问题仍显示为提示，不挡根目录。两个引擎都不能开机时才为 `false`；共用的阻断项失败会挡住两边。结果里还有 `engine_checks`，这台电脑能用的每种引擎一条 `{kind, ready, missing}`，`missing` 是缺的必需组件 id（`system-image`、`emulator`、`platform-tools` …），页面和脚本要判断某台能否开机，应读该实例引擎对应的 `engine_checks[].ready`：经典实例要经典组件，新引擎实例要 Android 17。「新引擎可用」就是新引擎开机检查里它自己那一项能过：程序齐全、是自编版（标记和文件对得上）、版本够新。检查只看盘上装着什么，不管镜像是从哪个入口装上的。页面里必需组件按上面的行显示，「下载组件」下载 Android 17 镜像，只在 `capabilities.components_fetch` 为 `true` 的平台上有。 macOS 无法确认的阻断项也视为未通过。页面不在主页上弹横幅，而是让顶栏的「组件」入口变红、一明一暗地闪，点开就是检查结果、必需组件和「下载组件」（还有可选组件）。检查项的 `cause` 可省略，`no_virtualization` 表示硬件虚拟化检查跑过、确实不可用（不是检查程序缺失或启动不了），页面据此列出开启虚拟化的步骤；地址带 `?open=components` 时直接打开它，旧的 `?open=check` 也一样。

### 游戏导入的浏览会话

使用 MuMu 或雷电时，每个页面每次选定来源可生成一个独立的 `browse_id`（最长 64 字节），在应用列表、目录浏览、估算、导入和结束浏览请求里沿用。未传编号的旧客户端共用该来源的默认会话。命令行不保留浏览会话。

### 存储用量 `/api/usage`

在「设置 → 存储空间」点「查看占用」或「重新统计」时才扫描当前根目录。按文件实际分配的字节数统计，跳过稀疏文件的空洞。硬链接只算首次遇到的路径。根目录外的 SDK 和问题包不在统计范围内。

- `external_instances` 为 true 时，合计也包括已核验的外部实例。`total_bytes` 是 `instances_bytes`、`components_bytes`（含程序和 SDK）、`cache_bytes`（含下载和更新目录、安装暂存目录 `sdk/.staging`、应用图标目录 `app-icons`）、`logs_bytes`（含根目录里的问题包）和 `other_bytes` 之和。
- `instances` 按 `index` 排序。每台的 `total_bytes` 包括数据盘 `data_bytes`、系统和 vendor 覆盖层 `overlay_bytes`，以及缓存、快照等 `other_bytes`。
- `free_bytes` 是根目录所在卷可用的字节数，未知时为 `null`。合计不含无法读取的项目（`unreadable`）及跳过的符号链接和重解析点（`skipped_links`）。两个计数都按条目计算，整棵子目录跳过时只计一次。

### Job

```json
{"id":"j12","kind":"start","index":8,"state":"running",
 "created_at":"2026-10-28T15:04:05+01:00","finished_at":"",
 "progress":{"step":"boot","message":"等安卓开机（已 18 秒）","done":2,"total":6},
 "result":null,"error":null,"warnings":[]}
```

实例导入、导出只在 `RootInfo.instance_archive_supported` 为真时显示（Windows 打包版新引擎）。请求只传本机完整路径，不上传文件。两个任务都可以取消；成功的 `result` 都是 `{path, instance}`，`path` 是备份路径，`instance` 是源实例或导入后的新实例。备份可能包含登录状态，勿公开分享。

- `kind`：`start` / `stop` / `install` / `create` / `components` / `collect-info` / `disk-compact` / `disk-reclaim` / `clone` / `export-instance` / `import-instance` / `app-root` / `playstore-install` / `playstore-uninstall` / `playstore-import` / `bridge-restore` / `gles32-on` / `gles32-off` / `update`（0.3.0 起没有重启，也没有显示 / 隐藏窗口）。
- `state`：`running` / `done` / `failed` / `canceled`。
- `target`：任务处理的是哪一个，用来分清「同一件事重试」和「另一件事」；只有这几种任务有：`install` 是上传的文件名，`import-game` 是来源、各应用的包名和勾选的文件夹（如 `mumu-0 com.example.game+files`；请求带了 `installation` 时来源写成 `mumu-0@<installation>`），`ksu-module-install` 是各模块的文件名；几个之间用空格隔开，按名称排序，`ksu-module-remove` 是模块 ID。其他任务没有这个字段。
- 新建期间，任务的 `progress.create_eta` 和实例的 `create_eta` 提供预计结束时间 `end_ms`（Unix 毫秒）和预计总时长 `total_ms`（毫秒）。`progress.remaining` 是事件发生时的预计剩余秒数，超时后省略。页面倒计时到期后只显示「新建中」，进度保持在 95% 直到完成。
- 初始化失败后进入 `create_stop` 清理时，进度保持在上次上报的值，省略 `create_eta` 和 `remaining`。正常关机仍有预计时间。
- 复制实例的 `progress.total` 为 1000。完整复制的 `copy` 阶段按已复制字节占比将 `done` 折算到 0–1000。共享复制可能先报告 `hash`、`store`、`layer`、`compare` 中的部分或全部阶段，随后 `copy` 对应 900–1000。登记副本可能仍未完成，请以 `Job.state` 判定结果。
- `progress.step`：开机用 emu 的 `launch` / `boot` / `tune` / `ime` / `first_boot` / `vulkan_fix` / `done`；关机（含等被取消的开机停下）是 `stop`，安装是 `install`，这两种做完是 `done`；整理磁盘进行中是 `disk_compact`（`total` 为 0，页面显示不定长进度条），做完是 `done`（`done` = `total` = 1000）；回收并整理依次是 `reclaim_boot` / `reclaim_trim` / `reclaim_wait` / `reclaim_stop` / `reclaim_compact` / `reclaim_restart`（开回来），每步没有百分比，做完是 `done`；装执行桥的每一轮是 `bridge`；商店的装、卸进行中是 `playstore-install` / `playstore-uninstall`（没有百分比）、做完是 `done`；导入时核对文件是 `verifying`、解压镜像是 `extracting`（`done` / `total` 是字节）；导入游戏是 `precheck` / `start` / `estimate` / `copy` / `install`（`done` / `total` 是整个导入的千分比，几个应用连着算；`copy` 里的 `remaining`、`speed` 和 `estimate` 行的 `estimate` 见 `import-game`）；新建是 `create`、其中几次开机的上述各步（开机做完是 `setup`）、`create_stop`、`done`，几次开机合成一条不回退的进度。`total` 一律 1000。
- 安装任务的 `result.apk` 是用户上传的文件名，不是服务端的临时路径（临时文件任务结束就删了）。
- `progress` 在没有进度时为 `null`；`result` 是 `StartResult` / `StopResult` / `InstallResult` / `DiskCompactResult` / `DiskReclaimResult` / `CloneResult` / `InstanceInfo`（新建）/ `PlayStoreResult` / `PlayStoreImportResult` / `GLES32Result`，没完成时为 `null`；`error` 失败时是错误对象，否则 `null`。
- 页面怎么提示失败：卡片下面不放失败提示框。有任务失败（`state` 为 `failed`，什么种类都算；`canceled` 不算），或有实例是 `create_failed` 而管理器里没有它的新建任务（比如命令行建的），而这一条还没看过时，标题行的状态条用红字写出来，展开是原因、下一步和按钮；同一件事（`kind`、`index`、`target` 都相同；`create` 和 `resume`、`start` 和 `bridge-restore` 各算一种）重试过的只看最近一次没被取消的，成功了就撤掉。点「查看详情」打开「问题反馈」并定位到那条（在「操作记录」里，带原因、下一步和按钮，内存不够的带「减少内存」）；没有任务的 `create_failed` 实例按任务的样子列在最上面。有画面的卡片不显示状态标签（读屏照旧读得到状态名），小卡片和列表没有画面，把状态写出来；「开机失败」「新建失败」时画面区写着失败，悬停是原因和建议，点画面区（或按 Enter、空格）打开「问题反馈」定位到那条任务；没有任务的新建失败定位到最上面那台实例的那一行。在状态条上点「知道了」、点「查看详情」（只算那一条），或从顶栏打开「问题反馈」把它们都列出来，就算看过；这一页开着时新出现的失败不算，仍留在状态条上，直到点「知道了」「查看详情」或重新打开这一页；看过的由后端记着（`/api/page-state` 的 `seen`，最近 200 条），刷新和下次打开管理器都不会再提示。软件渲染、磁盘空间这类一直在的状态不算失败，在状态条上用黄字提醒一次。弹窗开着时，失败提示在弹窗旁边。

`DiskCompactResult` 保留非负的 `freed_bytes`。`before_on_disk_bytes` 和 `after_on_disk_bytes` 是整理前后宿主实际占用，新增的 `on_disk_delta_bytes` 等于后者减前者，正值表示占用增大。`skipped=true` 表示检查通过、预计收益不足，未重写原盘；此时前后占用相等、变化和释放量均为零。结果还包含 `reclaim_threshold_bytes` 和可省略的 `estimated_reclaimable_bytes`，详见 [整理预算与结果契约](../../docs/protocols/COMPACT.md)。

`DiskReclaimResult` 的字段：`was_running`（开始时实例开着）、`restarted`（原来开着，已按原来的方式开回来；整理没做成时也会开回来）、`stopped`（原来关着，做完仍关着）、`trim_confirmed`（客体的 vold 报告了 /data 回收完成）、可省略的 `trim_timed_out`（等到上限，照常整理了）和 `trim_message`（没确认完成的原因）、可省略的 `reclaim_skipped`（没有 root，没试回收，只整理了）和 `reclaim_message`（没回收的原因）、`discard_max_bytes`、`compact`（`DiskCompactResult`，没做到整理时为 `null`）。
- 同一实例同时只能有一个任务在跑，第二个回 409 `busy`。普通开机过程中仍可关机。
- Windows 上，从执行桥第一次需要关机重开到这次开机任务结束，普通关机和强制关机都返回 409 `busy`（`error.details.reason` 为 `starting`）。若请求通过预检后才开始重启，或重启进度不可读，接口可能先返回 202，随后关机任务以同样的 `busy` 失败。两种情况都不会取消开机任务。
- 主动取消开机任务只停止等待，模拟器继续开机。关机打断开机时，开机任务返回 `canceled`，并带 `error.details.reason: "stopped"`。同一进程或不同进程发起关机都可能打断开机。
- `components`、`playstore-import` 和 `collect-info` 是根目录任务，`index` 为 `-1`，同时只跑一个；取消会传给诊断后端上下文。`components`、`playstore-import` 在跑时，开机、新建、商店的装卸回 409 `busy`，反过来也一样（它们会改 `sdk\`）。

### 批量新建 `CreateBatch`

- `{batch_id, cancel_requested, jobs: [Job…]}`：`jobs` 按新建顺序，包含本批全部成员。`batch_id` 仅对应当前管理器的这次提交，不是实例编号；只要最近的任务仍有一条属于这批，就能查询整批，未知或已过期 ID 返回 404。
- 仅批量新建的 `Job` 带 `batch_id` 和 `batch_stage`：`queued`（未轮到）、`active`（已轮到，结束后仍保留该值）、`not_started`（排队时就被取消，`state` 为 `canceled`）。已经申请整批取消时，成员还带 `batch_cancel_requested: true`。刷新页面可由 `/api/jobs` 找回当前批次。
- 整批取消后，排队的成员不再开始，当时正在新建的成员沿用新建自身的取消和正常关机流程；接口不等关机结束。已经提交成功的实例保留，取消得晚时当前一台仍可能成功。没初始化完的实例不自动删除，可在确认关机后恢复；未开始的成员不建实例。已结束的批次再次取消不做任何操作；取消不影响其他批次、实例或组件下载。取消单个成员时，其余成员仍依次处理。

### 事件流 `/api/events`

```
event: instances
data: <ListResult>          连上时立刻发一次，之后每 3 秒一次，任务每走一步也发一次

event: job
data: <Job>                 任务有任何变化时

event: log
data: {"time":"…","level":"info|warn|error","msg":"…","job_id":"j12"}   不属于任务的消息 job_id 是 ""

event: update
data: <UpdateView>          检查、设置有变化时，以及更新任务下载完以后

event: proxy
data: {"marks":[ProxyMark]} 按应用走代理的卡片标记，全量；连上时发一次（有过的话），之后有变化时

event: apps
data: {"index":3}           这台实例的应用名单变了，或回过 `reading: true` 的那次读取结束了，要用就重新 GET /api/instances/{i}/apps；连上时不补发

event: phone
data: <PhoneView>           手机访问的状态有变化时，内容同 GET /api/phone

event: ping
data: {}                    每 15 秒
```

### 手机访问 `PhoneView`

同一网络里的手机用浏览器看实例的画面、操作、开关机。实现在 `internal/phone`（手机口）和 `phone.go`（管理器这边）。只有 Windows 支持：别的平台 `GET /api/phone` 的 `error` 是 `unsupported`，其余接口回 422 `unsupported`。

**管理器的接口**（在本机的 `/api` 下，只给电脑上的页面用；都返回最新的 `PhoneView`）

| 方法 | 路径 | 请求 | 说明 |
| --- | --- | --- | --- |
| GET | `/api/phone` | | 全部状态 |
| PUT | `/api/phone` | `{enabled?: bool, port?: int}`，至少给一样 | 开关和端口（1024–65535，默认 20080） |
| POST | `/api/phone/network` | `{id, allow: bool}` | 允许在 `networks` 里的这个公用网络中使用，或撤回。允许时 `id` 要是电脑现在所在的公用网络，否则 404；撤回不要求，立即停止在这个网络上监听。只记住这一个网络，最多记 20 个 |
| POST | `/api/phone/pairing` | `{open: bool}` 或 `{renew: true}` | 页面开着时每 20 秒发一次 `open: true`，停了 60 秒或发 `false` 就不再接受配对，码作废。`renew` 换一组码。没开启时什么也不做 |
| POST | `/api/phone/request/{id}/refuse` | | 拒绝正在请求连接的手机，5 分钟内不再出现新的请求 |
| PATCH | `/api/phone/devices/{id}` | `{control: bool}` | 可操作，或仅查看；立即生效 |
| DELETE | `/api/phone/devices/{id}` | | 移除，立即断开 |
| POST | `/api/phone/devices/{id}/disconnect` | | 断开它正在看的画面，配对保留；手机上要点「切换到本机」才会再连。没在看时什么也不做 |
| POST | `/api/phone/devices/{id}/restore` | | 10 秒内撤销移除 |
| POST | `/api/phone/remote` | multipart，一个 `file` | 导入远程访问模块（见下），替换原来的；导入后是关闭的 |
| PATCH | `/api/phone/remote` | `{enabled?: bool, public?: bool}`，至少给一样 | 启用模块；允许模块接受公网来的连接。没导入 404 |
| DELETE | `/api/phone/remote` | | 停止并删除模块，经模块配对的手机全部移除 |
| POST | `/api/phone/confirm/{id}` | `{allow: bool}` | 允许或拒绝 `confirm` 里的手机 |

```
{"enabled","port","listening","error","suggest_port",
 "addresses":[{"name","url"}],
 "networks":[{"id","name","adapter","state":"public|allowed|unknown"}],
 "pairing":{"code","secret","expires_at"},          没有就省略
 "request":{"id","code","expires_at"},              没有就省略
 "devices":[{"id","name","last_seen","control","using"}]}
```

- `error`：`port_in_use`（`suggest_port` 是可用的端口，没找到是 0）、`public_network`（当前是 Windows 里的公用网络，用户还没有允许）、`network_unknown`（Windows 还没有说出当前网络的类型：刚连上时会有几秒，一直这样多半是「Network List Service」服务没在运行；连续 3 次读不出网卡或网络类型时也是它，局域网停止监听；不满 3 次时，网卡、地址和网关都没变的局域网照常使用）、`virtual_adapter`（能上网的是一块认不准的虚拟网卡，例如网桥或网卡聚合）、`offline`（没有可用的网络）、`unsupported`，正常是空串。除 `port_in_use` 以外都表示一个地址也没在监听。`using` 是手机正在看哪一台，没看就省略。
- `networks` 是要用户留意的局域网，专用网络不列。`state`：`public` 是公用网络，没有监听；`allowed` 是用户允许过的公用网络，正在使用；`unknown` 是类型还不知道，没有监听。`name` 是 Windows 里的网络名，`adapter` 是网卡名。`id` 为空的不能允许（没有默认网关，以后认不出是不是同一个）。有几个局域网时，只要有一个在监听 `error` 就是空串，其余的仍列在这里。
- `pairing` 只在页面开着时有。输错 5 次后它会消失，要 `renew` 才有新的。多组码累计输错 20 次后也一样，直到电脑上的页面关闭（`open: false`）后重新打开、换一组码，或者有手机配对成功。只是停发一阵再接着发，会换新的码，但不清零。二维码的内容是 `<url>/#p=<secret>`。
- 设置和已配对的手机按 Windows 用户和根目录存在 `%LOCALAPPDATA%\ModAVD\phone-<根目录哈希>.json`，只有钥匙的哈希。文件读不出或内容不对时，按没开启、没有配对过处理。
- 开着手机访问时，管理器不会因为没有窗口或空闲而退出。

**远程访问模块**（`internal/remotemodule`、`internal/phone/remote.go`）

管理器自己只有局域网一种访问方式。模块是用户用另一个仓库的源码自行构建的程序，不随 ModAVD 发布，也没有下载入口。没导入时，`PhoneView` 里没有下面这些字段，也不启动任何东西。

```
"remote":{"version","enabled","state":"off|starting|ready|failed|changed","reason","public","can_public","public_idle"},
"confirm":{"id","number","name","via","expires_at"},        有手机在等确认时才有
"addresses":[…,{"name","url","via":"mesh|public"}],  "devices":[{…,"via":"mesh|public"}]
```

- 导入时只看文件，不运行：要是 x64 的 exe，里面有 `MODAVD-REMOTE-MODULE interface=1 version=<版本>;`。接口版本不同就拒绝。文件放在 `%LOCALAPPDATA%\ModAVD\phone-<根目录哈希>-module\`，并记下 SHA-256；每次启动前核对，不一致就停用（`changed`），要重新导入。运行期间文件不能被替换。
- 开启了手机访问并启用了模块时才运行：`modavd-remote.exe serve --interface 1 [--public]`。它在只属于管理器的作业对象里，关闭手机访问、停用、移除或管理器退出时结束。意外退出后重新启动，间隔从 2 秒翻倍到 5 分钟。
- 标准输入输出是一条不加密的 HTTP/2 连接，管理器是服务端，模块把手机的请求原样转过来（`:authority` 是手机访问的地址）并加上 `Modavd-Way`（`mesh` 是用户自己的私有网络，`public` 是公网）和 `Modavd-Peer`（来访者的地址和端口）。手机自己带的同名请求头由模块去掉。管理器不为模块监听端口。标准错误每行一个 JSON：`{"state":"starting|ready|failed","reason","ways":[{"kind","url"}],"public"}`，`public` 表示模块自己的设置允许公网。
- `reason`：`setup`（模块还没设置好）、`expired`（要重新设置）、`offline`、`in_use`（另有一份在运行）、`no_public`（公网方式开不了），其他是空的。
- `public` 网址必须是 HTTPS，管理器里没有允许公网时不接受。连续 7 天没有手机从公网连接就自动不再允许（`public_idle`）。
- 经模块来的请求走同一套接口、钥匙和检查，只有「来源同网段」这一条换成「来自这条管道」。另外更严：只能扫描二维码，不能用 6 位码，也不能请求连接（都是 403 `scan`）；`POST /r/pair` 带 `secret` 时返回 202 `{"confirm":{"number","ticket","wait_s"}}`，电脑上要核对数字并允许，手机用 `{"ticket"}` 反复来问，允许后才得到钥匙；只能查看，不能改成可操作（ModAVD/ModAVD#835 解决之前）；配对满 30 天失效，不续期；钥匙只在配对时的那种方式下有效；同时只能有一台在看画面，不占局域网手机的名额。

**手机口**（`http://<电脑的地址>:20080`，明文 HTTP，默认关闭）

- 只监听物理网卡（包括交给了 Hyper-V 外部交换机的）的私有 IPv4 地址（RFC 1918）。虚拟网卡一律不监听，不看名字和地址，它是唯一的网卡时也一样。Windows 里的公用网络要用户允许过才监听。不监听 `127.0.0.1` 和 `0.0.0.0`。网卡和地址变了，几秒内跟着变。
- 只接受同一网段来的连接。局域网以外的地址、这台电脑自己（隧道、端口转发、安卓实例都是从本机连过来的）、带 `X-Forwarded-*`、`Forwarded`、`Via`、`X-Real-IP`、`CF-*` 这类转发头的请求一律拒绝。
- `Host` 必须是所连的地址加端口。POST 要带正确的 `Origin`。GET 带了 `Origin` 的也要对。画面流必须带请求头 `X-ModAVD: 1`，别的来源的网页加不了这个头。
- 钥匙在 cookie `modavd_phone_<随机>` 里（HttpOnly、SameSite=Strict），30 天没用就失效，用一次续一次。最多 20 台手机，每台手机最多 16 条连接。没有有效的钥匙，除页面、`/r/hello`、`/r/pair` 以外都是 401 `unpaired`。
- 没列在下面的路径和方法都是 404。错误体是 `{"error":{"code":"…"}}`，没有给人看的句子。

| 接口 | 说明 |
| --- | --- |
| `GET /`、`GET /p/<文件>` | 手机页面（`internal/ui/phone/web`），不要钥匙，里面没有数据 |
| `POST /r/hello` | 请求连接，电脑上出现一组 6 位码。返回 `{"wait_s"}`。429 `slow_down`（10 分钟最多 6 次，或刚被拒绝过）、403 `closed`（累计输错太多次，要先到电脑上重新打开页面或换一组码） |
| `POST /r/pair` | `{"secret"}` 或 `{"code"}`。成功后设 cookie，返回 `{"device":{"name","control"}}`。403：`pair_wrong`（带 `left`）、`pair_over`、`pair_closed`、`refused`、`pair_full` |
| `GET /r/state` | `{"device":{"name","control"},"instances":[{"index","title","state","portrait","progress","note","no_text"}]}` |
| `GET /r/events` | SSE：`state`（内容同上）、`ping`、`bye`（`{"why":"removed\|expired\|off"}`，之后断开） |
| `POST /r/instances/{i}/start` | 后台开机，不带窗口。202 |
| `POST /r/instances/{i}/stop` | 正常关机，3 秒内可以取消。202。没有强制关机 |
| `POST /r/instances/{i}/cancel` | 取消正在等的关机，或正在开的机。202 |
| `GET /r/instances/{i}/thumb?edge=480` | 一张 JPEG，每台实例每秒最多重取一次，每台手机每秒最多要 20 张 |
| `GET /r/instances/{i}/screen?edge=1280&fps=12&q=75[&take=1][&layout=1]` | 画面流，每台手机每秒最多开 5 次。边长最多 1600，每秒最多 20 帧，质量最高 85。同一台只给一部手机看，409 `taken`，`take=1` 接管。同时最多两部手机，429 `too_many` |
| `POST /r/instances/{i}/input` | `{"type":"tap","x","y","layout"}`、`{"type":"swipe","x","y","to_x","to_y","ms","layout"}`、`{"type":"key","key":"back\|home\|recents"}`、`{"type":"typing","ops":[…]}`、`{"type":"typing_end"}`、`{"type":"touch","layout","fingers":[…]}`（同上面实例的 `input`；`touch` 只用于状态里带 `touch` 的实例，每台手机每秒最多 130 次）；旧页面用的 `{"type":"text","text"}` 保留（最多 2000 字）。坐标是画面上的比例（0–1）。每台手机每秒最多 20 次 |

- `start`、`stop`、`cancel`、`input` 和 `take=1` 要「可操作」，否则 403 `view_only`。前三个没有选项，请求体可以不带。
- `state`：`on`、`off`、`boot`、`grace`（3 秒后关机）、`stop`、`create`、`fail`、`half`（新建未完成）、`blocked`（要到电脑上处理）。`progress` 是 `{"step","share","left_s"}`，不知道的省略；`step` 是 `boot1`–`boot3`、`new1`–`new4`。
- `no_text`：运行中的实例不能打字时才有，值就是打字会得到的错误码：`ime_window`（在电脑上开着窗口）或 `ime_unavailable`（安卓 14）。没有它不保证能打：宿主输入法有没有响应，要到打字时才知道。
- 画面流是 `application/octet-stream`，一条接一条：4 字节大端长度（只算内容）、1 字节种类、内容。种类 `1` 是 `{"w","h"}`，`2` 是一帧 JPEG，`3` 是 `{"why":"taken\|off\|removed\|lost"}`（之后断开），`0` 是保活。画面没变就不发。
- 手机要点击或滑动，请以 `layout=1` 打开画面流。种类 `1` 会多带一个 `layout` 字符串，布局变了即使宽高相同也会重发。收到后暂停触摸，等对应 JPEG 画完再用该标识。方向待确认时标识为空。应用启动期间临时转屏时，已有画面的流会等到转屏结束再更新。普通换帧沿用标识，转屏、重连或接管后旧标识失效。点击和滑动缺少有效标识时回 409 `stale_screen`，不要重放。旧页面需刷新，旧服务端仍可看画面。
- 打字走宿主输入法，先核对对面真是它才发。实例在电脑上开着窗口时输入法被窗口占着，回 409 `ime_window`。没有点中输入框是 409 `no_field`。用不了宿主输入法是 409 `ime_unavailable`。
- 其他错误码：400 `bad_request`，403 `forbidden`，404 `not_found`，409 `off`（实例没在运行）、`busy`、`blocked`，429 `slow_down`，500 `internal`。
- 手机的名字和地址只写进这台电脑的日志，问题包里会去掉。码、钥匙、画面和打的字都不记。

### 按应用走代理 `ProxyView`、`ProxyMark`

`ProxyView` 是 `AppProxyResult` 的全部字段（和 `modavd proxy <i> --json` 的 `data` 相同：`index`、`enabled`、`server`、`apps`、`dns`、`applied`、`notes`、`guest`、`guest_error`、`error`；`guest_error` 是实例开着但问不到客体时的原因），加上 `mark`：实例开着、开完了机、没在开机或关机、设置开着且名单不空时是一个 `ProxyMark`，否则是 `null`。

用 `PUT` 传 `{"enabled":false,"server":""}` 清除代理地址并关闭代理，保留应用名单，等同于 `modavd proxy <i> --clear`（或 `--server=`）。只传 `{"enabled":false}` 会保留地址。代理仍开着时不能把地址设为空。

- `applied`：GET 是 `""`；PUT 是 `now`（客体里已生效）、`failed`（客体没接受，`error` 说为什么）、`booting`（正在开机，开完马上生效）、`next_boot`（没开机）、`off`（关了，客体里不留它的程序和规则）。
- `ProxyMark` 是 `{"index","tone","text","unreachable"?}`：
  - `ok`：客体里的程序在跑、规则就位，代理通着。
  - `warn`：规则缺了几条、正在补；或者客体最近一次经代理的连接没成功，但这台电脑上能连到代理（可能是目标本身没回应）；或者这次没问到客体（adb、su 没回应）。
  - `err`：名单里的应用现在断网或直连：客体里没有它在跑、规则挂不上，或者代理连不上（客体最近一次连接失败，这台电脑上也连不上）。
  - `text` 是给人看的一句话。
  - `unreachable`：`true` 表示名单里的应用断网是因为代理连不上（这台电脑上也连不上）；其他情况没有这个字段。
- 卡片的标记：页面连着时，服务每 30 秒问一次每个开着这个设置、已开机的实例（一条 root 命令），实例的状态或设置一变就马上问；正在开机、关机或做开机后设置的不问。GET、PUT 的结果也会更新标记。
- 没开机的实例没有 `ProxyMark`：页面按 `InstanceInfo.app_proxy`（只读配置的概要）显示「下次开机生效」。

### Google Play 商店 `PlayStoreStatus`、`PlayStoreImportResult`、`PlayStoreResult`

Apple Silicon macOS 的 Android 17 Google Play ARM64 镜像已含商店。`PlayStoreStatus` 的 `archive` 和 `download_bytes` 表示完整镜像，`ready` 检查文件和版本，`install_supported` 为 false。独立导入会在读取上传内容前返回 `unsupported`。Windows 经典引擎仍可导入 API 34 x86_64 r14 的商店文件。

经典引擎的商店是可选的。Windows 上不再提供下载（以前下好的文件照常能用），自行导入后，五个文件保存在 `sdk\playstore\` 下，按需装进经典实例。

- `PlayStoreStatus`（`GET /api/components` 的 `play_store`，和 `modavd components status --json` 的 `data.play_store` 相同）：`{"dir","ready","source","version","archive","download_bytes","install_supported","files":[{"name","guest","size","present"}]}`。
  - 新引擎的系统镜像自带商店。`GET /api/components?engine=next` 返回的 `ready` 表示镜像状态检查所需的文件都在，`dir` 和 `version` 是镜像目录和修订号，`archive` 和 `download_bytes` 是镜像压缩包的文件名和字节数。商店无需单独安装，`files` 为 `[]`，`source` 为 `""`，`install_supported` 为 `false`。
  - 经典引擎的 `ready` 表示五个商店文件都在、大小正确且 `source.properties` 中的版本匹配。「补全 Google Play 商店」按钮据此决定直接安装还是先引导用户导入文件。不再提供下载；导入和装进实例时还会核对 SHA-256。`source` 为 `download`（以前下载的）、`import`（导入）或 `""`（没有或来历不明）。
  - 经典引擎的 `files` 依次列出 `Phonesky.apk`、`PrebuiltGmsCore.apk`、`GoogleServicesFramework.apk`、`PartnerSetupPrebuilt.apk`、`play_store_fsi_cert.der`。`guest` 是装进实例后的路径，`present` 表示文件存在且大小正确。
- `PlayStoreImportResult`（`playstore-import` 任务的结果，同 `modavd components import-playstore --json`）：`{"root","from","used","kept","skipped","set_aside","status":PlayStoreStatus}`。
  - `from`：`zip`（给了压缩包）或 `files`（给了文件本身）；`used`：核对通过、用上了的文件（按上传时的文件名）；`kept`：这次没给、根目录里原有且核对无误留下的。
  - `skipped`：根目录里五个文件本来就齐全，给的文件也核对过了，什么都没改。
  - `set_aside`：原来不完整的 `sdk\playstore` 改名后的位置（`sdk\playstore.incomplete-<时间>`），没有是 `""`。
- `PlayStoreResult`（`playstore-install` / `playstore-uninstall` 任务的结果，同 `modavd playstore <i> … --json`）：`{"index","action","state","installed","files","restarted","stopped","warnings"}`；`state` 是做完后客体里的情况：`installed`、`absent` 或 `partial`（还有没放到位的 `.new` 也算 `partial`）。
- `InstanceInfo.play_store`（bool）：这台实例装着商店（按 `mas-avd.json` 的记录，装成功后为 `true`，移除后 `false`；不问客体）。按钮据此显示「补全 Google Play 商店」或「移除 Google Play 商店」，装着时再加一项「复制 GSF ID」（开机后可用）；`bridge` 为 `off` 的经典实例装不了（会回 `no_bridge`）。
- `InstanceInfo.play_store_partial`（bool）：上次补全中途失败、没能全部撤回（`mas-avd.json` 记的是 `"partial"`）。这时 `play_store` 为 `false`，页面「补全」和「移除」都给；`bridge <i> uninstall` 照样拒绝。

### 报告 GLES 3.2（实验）

有的游戏在清单里要求 GLES 3.2，Play 商店按 `ro.opengles.version` 把 ModAVD（报 3.1）判成不兼容。这个开关只把实例报的版本改成 3.2，实际渲染仍是 3.1：走 Vulkan 的游戏能用，真要 GLES 3.2 渲染的应用会装得上、打不开。默认关，按实例开；要执行桥（改的是它带来的可写系统镜像覆盖层）。

- `GLES32Result`（`gles32-on` / `gles32-off` 任务的结果，同 `modavd gles32 <i> … --json`）：`{"index","action","state","enabled","prop","restarted","stopped","notes","warnings"}`；`state` 是做完后客体里的情况：`on`（行在，客体报 196610）、`off`（行不在，客体不报 196610），还有没冷启动完的 `pending-on` / `pending-off`；`prop` 是客体的 `ro.opengles.version`；`notes` 在实例装着 Play 商店时有一条：商店会记着旧的设备信息，要到 设置 → 应用 → Google Play 商店 → 存储 清除数据（账号不会退出）。
- `InstanceInfo.gles32`（bool）：开关的记录（`mas-avd.json` 的 `gles32`；不问客体）。界面据此在实例设置的「OpenGL ES 版本」显示 3.1 或 3.2，点击后更改；`bridge` 为 `off` 的实例开不了（会回 `gles32_no_bridge`），已经开着的仍可关。
- 页面选文件和装 APK 一样：`<input type="file">`（可多选），每个文件追加一个 `file` 字段，用 `FormData` 发 `multipart/form-data`。

### 平台能力 `RootInfo.capabilities`

`RootInfo.capabilities` 说明这一版管理器在这台电脑上能做什么，和实例无关。它随 `/api/info` 的 `root`、`/api/instances`（和 `instances` 事件）、`/api/check` 一起给出，命令行的 `list --json`、`check --json` 也有。七项都是布尔值，总会给出；后端按同一份判断放行或拒绝：

| 字段 | 管哪些接口 | Windows | Linux | Apple Silicon macOS |
| --- | --- | --- | --- | --- |
| `reports` | 导出问题包、复制配置信息 | 是 | 是 | 是 |
| `components_fetch` | 补全组件和它的许可协议 | 是 | 否 | 是 |
| `update` | 检查更新、更新设置 | 是 | 是 | 是 |
| `update_credentials` | 保存 Mirror 酱 CDK 和 GitHub token，把更新源设为 Mirror 酱 | 是 | 否 | 是 |
| `open_folders` | `POST /api/open` 打开目录和网页 | 是 | 有桌面环境和 `xdg-open` 时 | 是 |
| `windows_features` | `POST /api/open` 的 `windows-features`、`firewall`、`module-source` | 是 | 否 | 否 |
| `frame_generation` | 补帧和超分辨率的设置和组件 | 是 | 否 | 否 |

macOS 上不带 cgo 的构建，前四项是 `false`，`engine_caps` 的 `window_show`、`window_hide` 和 `window_detach` 也是 `false`。

### 引擎

Windows 新引擎在 `engines` 和 `engine_caps` 中通过 `storage_dir: true` 表示新建和复制时支持指定存放位置。请求的 `storage_dir` 是本地 NTFS 或 ReFS 固定磁盘上、整包外已有文件夹的绝对路径。自动选编号会跳过目标位置已有的同名文件或文件夹。省略或传空字符串使用默认位置。`path` 是实际实例路径。若 `storage_unavailable: true`，存放位置不可用、无法核对归属或删除未完成。此时 `path` 为空，编号仍保留。

Windows 实例列表中若同时有 `storage_unavailable: true` 和 `storage_removing: true`，实例无法启动或复制。只提供单独确认的「继续删除」。根据确认时的列表项，给 `DELETE /api/instances/{i}?confirm=1` 追加一个参数。

- 有 `local_removal_id` 时用 `&resume_storage=local.<local_removal_id>`，仅清理默认位置的空目录及其登记。
- 有 `delete_pending_id` 时用 `&resume_storage=pending.<delete_pending_id>`。默认位置或外部存放位置的实例尚未删完，必须再次确认会删除文件夹内的所有剩余文件。
- 两个字段都没有时才用 `&resume_storage=1`。外部实例的数据已删完，可能还需清理空目录或本地登记。

两个标识都是字符串，须原样传回。确认期间若出现新文件，或实例、登记、删除标记发生变化，旧确认会失效。若标识改变或消失，关闭旧确认框。刷新列表后重新确认，不得回退到普通删除。管理器清除旧实例的设置后才释放编号。

外部实例有 `storage_unavailable: true` 且未标记 `storage_removing` 时，先检查外部存放位置。若有 `storage_root_moved: true`，请从原路径打开 ModAVD。只有用户单独确认不再需要该登记时，才可调用 `forget-storage`。移除后，即使存放位置恢复，实例也不会自动重新出现。

`/api/check` 的 `disk` 项和 `engine_checks` 以默认存放位置为准。仅因默认盘空间不足而未通过时，页面仍可提交另一盘上的新建或开机请求。后端检查目标目录，剩余空间不足 8 GiB 或无法读取时拒绝操作。

管理器的新建对话框不提供引擎选择：Windows、Linux 和 macOS 新建的都是 Android 17（新引擎）。不需要预览开关；缺组件仍走现有检查和补全流程。命令行和 HTTP 新建接口省略引擎时也是它；显式给 `classic`，Windows 回 400，Linux 和 macOS 回 422 `unsupported`。此默认不影响已有实例。经典实例只在 Windows 上能运行。`RootInfo.engines` 是新建表单可以选的引擎（现在只有 `next`），`RootInfo.preview_engines` 在有额外引擎可选时为 `true`（预览机制还在，留给以后的引擎）。没有额外引擎时这两个字段都不出现，页面和经典实例的 JSON 与以前一样；在不支持新引擎的宿主上，显式请求 `next` 回 422 `unsupported`。

- `RootInfo.engines`：新建表单可以选的引擎（现在只有 `next`），每项是 `{kind, force_stop, window_show, window_hide, window_detach, window_fps, app_root, device_profile, render_modes, graphics_backends, known, boot, resume, bridge, play_store, kernelsu, guest_lib_patches, app_proxy, app_keepalive, smart_memory_optimization, diagnostics, gles32, disk:{info,compact,trim,download_disk,grow}, keymap, keymap_manage, memory_choices, default_memory_mb, min_memory_mb, max_memory_mb, cpu_choices, default_cpu, min_cpu, max_cpu, default_fps, min_fps, max_fps, fps_choices}`。新引擎的 CPU 核数和内存（MB）接受最小值与最大值之间的整数，含两端。新写入的目标刷新率只能选 `fps_choices`。以前保存的 1–1000 Hz 在读取和启动时保留；修改其他字段不应提交 `fps`。`cpu_choices`、`memory_choices` 只是推荐值。目标刷新率不保证实际帧率。没有范围字段的旧版本仍按原档位处理。
- `InstanceInfo.engine`：`next` 是新引擎；没有这个字段是经典引擎。不认识的字符串照原样给出，键在但不对（不是字符串）时是 `unknown`（引擎不明：不能开机、新建、改设置或碰磁盘，只能列出、看信息和删除）。
- `InstanceInfo.engine_caps`：这台实例的引擎能做什么，字段同 `RootInfo.engines` 的一项（不含 `kind`）。页面据此不显示引擎做不到的菜单项（执行桥、商店、KernelSU、磁盘工具、按键映射等），而不是显示了再报错：卡片和列表的主按钮、画面点击、「更多」菜单用同一份能力判断。`boot` 是这一版后端能不能开机，`resume` 是能不能恢复初始化（重试初始化），两者都是后端的实际判断（新引擎的开机还在接）；`known` 为 `false` 时都不能，只有查看、打开目录和删除照旧。`play_store`、`app_root` 等字段还和实例有关，以这里的为准，不看 `RootInfo.engines`。下面几项由后端的检查直接给出，为 `false` 时对应的请求回 422 `unsupported`，什么也不改：
  - `force_stop`：能不能强制关机。macOS 是 `false`，只能同步数据后正常关机。
  - `window_show`、`window_detach`：能不能给运行中的实例打开窗口、关闭窗口而不关机。Windows 和 macOS 是 `true`；Linux 要有 X11 或 XWayland（设了 `DISPLAY`）才是 `true`。窗口程序装没装、macOS 的独立窗口绑没绑定，要到操作时才知道。
  - `window_hide`：能不能隐藏已有窗口。Windows 和启用 cgo 的 macOS 支持，Linux 始终为 `false`。
  - `window_fps`：窗口能不能显示 Android 帧率（`show_window_fps`）。macOS 是 `false`。
  - `app_root`：能不能给应用授予超级用户权限。只有 Windows 上使用 Google Play 镜像的新引擎实例是 `true`。
  - `device_profile`：能不能选机型、改 CPU 和 GPU 名称。Windows 和 Linux 是 `true`；这台现在能不能选，看 `GET /api/instances/{i}/device-options` 的 `profile_available`。
  - `graphics_backends`：`graphics_backend` 能选什么。Linux 是 `["vulkan","opengl"]`，其他平台不能选，省略。这台实例有没有这个设置，看有没有 `config.graphics_backend`；现在能不能选 OpenGL，看 `device-options` 的 `opengl_available`。
  - `render_modes`：实例 `modavd.toml` 的 `next_render_mode` 能写什么：`hardware`（用显卡）、`software`（只用处理器）。macOS 只有 `hardware`，设成 `software` 的实例开机时回 422 `unsupported`。没有修改它的接口；这台实例现在用哪种看 `InstanceInfo.gpu_mode`，`host` 就是 `hardware`。
- 处理器和显卡的设置各看哪个字段：核数看 `min_cpu`、`max_cpu`、`cpu_choices`，CPU 和 GPU 名称看 `device_profile`，用哪块物理显卡看 `Info.host_gpu_supported`，图形后端看 `graphics_backends`，硬件还是软件渲染看 `render_modes`。
- `GET /api/components?engine=next`：新引擎那一套组件（它的启动器、API 37 系统镜像、平台工具），每项同经典的 `components`（`id`、`name`、`installed` 等），并带 `engine: "next"`。新建表单在提交新引擎的新建前用它：`emulator` 没装、不是自编版或太旧时只提示重新安装或更新整包，不给下载；只缺 Google 的组件时给「下载 API 37 镜像」。不支持新引擎的宿主回 422 `unsupported`。
- `POST /api/components/fetch` 的 `engine: "next"`：补全新引擎的组件，见上表；进度、取消沿用补全任务。
- 新引擎的新建、开机返回 `not_ready` 时，`error.details.missing_components` 说明缺的是哪一部分（见「错误」）：有 `system-image` 可以去补全，页面给下载入口；有 `emulator` 只能重新安装或更新整包。页面不会把人导到经典的组件页。

### 数据盘 `InstanceConfig.data_disk_mode`、`InstanceInfo.data_space`

- `config.data_disk_mode`：`auto`（自动扩盘：数据盘一开始就是 256 GB，按实际写入占电脑硬盘；`mas-avd.json` 没写模式的旧实例也是，下次开机前扩到 256 GB）或 `manual`（指定大小，`data_partition_gb` 就是用户给的）。新建和设置里二选一，选指定大小才有大小输入框。
- `data_space`：`{"free_bytes","total_bytes","checked_at","low","host_bytes","shared_object","shared_bytes","host_free_bytes","state","message","advice"}`，和 `modavd info` / `status --json` 的 `data_space` 相同，不问客体。
  - 每次开机后读一次客体 `/data` 的剩余（`free_bytes` / `total_bytes`，`checked_at` 是那时）；剩余不到 5 GB 或不到 10%、并且读数就是现在这个大小的，是 `low`。
  - `host_bytes` 只计本实例的数据盘文件占用，`host_free_bytes` 是所在卷的剩余空间。读不到是 `-1`。
  - 可选的 `shared_object` 标识只读共享盘，`shared_bytes` 为该盘及索引的占用。汇总多台实例时，相同 `shared_object` 只加一次。
  - `state`：`""`（没什么要说的）、`low`（数据盘快满）、`host_low`（自动扩盘、电脑硬盘剩余不到 20 GB）。
  - `message`、`advice` 是给人看的一句话和带命令的建议，`state` 为 `""` 时是空的。管理器把它们写在卡片上实例名的悬停提示里（一种一行），卡片上没有提示框。

### 语言和时区（Windows）`RegionalResult`

`RootInfo.game_import_supported` 在能从模拟器导入游戏时（Windows）为 `true`，否则可省略，页面据此决定显示不显示「从模拟器导入游戏」。`RootInfo.homepage_supported` 在能用默认浏览器打开项目主页时（Windows、Apple Silicon macOS，或有桌面环境和 `xdg-open` 的 Linux x64）为 `true`，否则可省略，页面据此决定左上角名字可不可点。`RootInfo.regional_supported` 在支持这组设置时为 `true`，否则可省略。Windows 的 `InstanceInfo.regional` 是只读配置概要：`{language, time_zone, pending_language?, pending_time_zone?, last_language?, error?}`；`pending_time_zone: true` 表示下次冷启动要设一次时区。缺少 `instances.<i>.regional` 的旧实例返回两个 `preserve`，普通开机不会替它补默认值。页面不再显示这两项，也不再读安卓里的当前值（ModAVD/ModAVD#372）。

新建、修改接口接受 `language` 和 `time_zone`（页面不发，留给脚本）。语言是 `host`、`preserve` 或 `zh-CN`、`en-US` 等语言标识；时区是 `host`、`preserve` 或 IANA 名称，`UTC` 归一为 `Etc/UTC`。Windows 新建默认两项 `host`。两项都只设一次：新建后第一次开机，或修改后的下次冷启动；之后不覆盖安卓里的更改（时区要随带补丁的模拟器）。`preserve` 取消待应用语言；时区的 `preserve` 是管理器不传时区，由模拟器自己判断（Windows 上模拟器认不出宿主时区，安卓会用 GMT）。运行中修改等下次冷启动生效，接管运行中的实例不会应用刚保存的语言或时区。

`RegionalResult` 只用于命令行 `modavd regional <i> --json`，HTTP 接口里没有。它是 `{index, supported, config, host_language?, host_time_zone?, host_errors?, guest, guest_error?}`。`config` 是上述概要，`last_language` 只表示上次请求设置的语言。`guest` 是从安卓系统属性读取的 `{language, time_zone}`：`language` 取语言列表的第一项，时区属性没设过时 `time_zone` 是 `""`；关机、忙碌或不可访问时为 `null`。宿主时区无法映射时，启动日志警告、这次不传时区；读取宿主语言失败则在写入新建/修改前返回 `not_ready`。

开机结果的可选 `language_pending: true` 表示本次语言请求失败、后续 `start` 可重试；原有 `setup_pending` 仍只表示待处理的客体库补丁。两个状态都保留本次开机的设置标记。

### 更新 `UpdateView`

`update.Status` 的全部字段（和 `modavd update --json` 的 `data` 相同：`root`、`updatable`、`not_updatable_reason`、`current_version`、`engine_damaged`（可选，仅在能确认整包版本且引擎文件不完整时为 `true`，不能仅凭 `current_version` 为空判断）、`current_build`、`source`、`channel`（更新通道，`stable` 或 `beta`；`beta` 时版本字段可能是 `vX.Y.Z-beta.K`）、`cdk_set`、`github_token_set`、`checked`、`check_error`、`latest_version`、`latest_source`、`latest_size`（最新版整包的字节数，不知道时为 0）、`github_newer`（GitHub 上比 `latest_version` 更高的版本，没有是 `""`）、`update_available`、`linux_package`（整包是不是 Linux 的，见下「Linux 整包」）、`package_id`（这次检查到的那一个 Linux 整包，没有是 `""`）、`required_automas`、`required_updater`、`updater_upgrade_required`（可选，存在新版但必须先升级更新器；不改变 update_available 的含义）、`next_only`、`release_url`、`phase`、`prepared_version`、`last_result`、`recovered`、`updated`、`message`、`advice`（可选，不能更新或更新器需先升级时的操作说明）、`notices`），加上 `cdk_tail`、`github_token_tail`（已保存凭据的末四位，供用户辨认；没有或不足 12 个字符时为 `""`，命令行不输出）、`checking`、`checked_at`（RFC 3339，本次启动后没查过是 `""`）、`error`（上次检查的错误对象，没有是 `null`）、`can_install`（可以试 `POST /api/update/apply`：管理器知道怎么重新打开自己）、`prepared_update`（已暂存新版或能补齐引擎文件的同版本整包）、`install_by_cli`（`can_install` 的反面：只能用命令行装）、`handoff`（上次点「更新」交给命令行以后命令行留下的结果 `{id, at, ok, updated, version, message, error: {code, message, advice, output} | null}`，`output` 是原始错误，没有时不出现；没有收到本次交接 ID、结果已被任一窗口领取、或者结果超过 30 分钟，是 `null`）。

- `last_update_failure` 为管理器发起的更新最近一次失败的详情 `{code, message, advice, output}`（`output` 是原始错误，没有时不出现），重新打开管理器仍可查询。成功交接、已安装版本变化或有更新的 `last_result` 后返回 `null`。
- `POST /api/update/settings` 的 `proxy` 接受 `host:port`（默认 HTTP）或带 `http://`、`https://`、`socks5://` 前缀的地址。必须指定端口，不能带用户名或密码。管理器与 `modavd update` 共用当前用户的[更新代理](../../docs/zh/maintenance.md#更新代理)。
- `github_mirror` 控制 [GitHub 下载镜像](../../docs/zh/maintenance.md#github-下载镜像)，独立于 `proxy`。传 `""` 先试 GitHub，再试内置镜像。传 `"off"` 只用官方链接。传 HTTPS 前缀时先试自定义镜像，再试 GitHub 和内置镜像，跳过重复地址。前缀可带子路径，末尾的 `/` 可省略，不能含凭据、查询参数或片段。
- `GET /api/update`、设置响应和 SSE 的 `update` 事件返回布尔值 `proxy_set`（是否手动指定代理）和字符串 `github_mirror_mode`（`auto`、`off` 或 `custom`），不回显地址。保存设置或检查版本均不验证镜像是否可用。
- 打开设置页时检查一次更新。更改更新源，或保存、清除 CDK、token 或更新代理后，页面会再检查一次。也可手动点「检查更新」。GitHub token 用于 GitHub 官方版本查询和附件下载。第三方镜像能看到公开链接和出口 IP，不会收到 GitHub token 或 CDK。
- 更新通道是这个根目录的设置，存在 `mas-avd.json` 的 `updateChannel`。换通道后，之前那个通道的检查结果不再返回，页面会再检查一次。
- 更新源和 CDK 是当前系统用户的设置，管理器和命令行更新时都按它来；AUTO-MAS 自己的更新器用 AUTO-MAS 的设置。Windows 使用 `%LOCALAPPDATA%\ModAVD\update-settings.json` 和 DPAPI；macOS 使用 `~/Library/Application Support/ModAVD/update-settings.json`，CDK 的随机 AES-GCM 包装密钥保存在当前用户的 Keychain。钥匙串锁定或未授权时无法保存新凭据，不弹授权框，不保存明文密钥。只切换更新源或清除某项凭据时，无需重新加密其他凭据。
- 「更新」（`POST /api/update/apply`）：管理器不能在自己运行时换掉自己，所以分三步。
  1. 任务（`kind` 是 `update`，根任务）先下载、按清单核对、暂存好新版。这个阶段可以开机、关机、新建和操作实例，但与其他根任务互斥。已经是最新就到此为止，结果 `handoff` 为 `false`。Prepare 回 `update_unavailable` 时，只有暂存指纹和版本记录仍相符、且暂存包比已安装的已知版本新或可用同一版本补齐引擎文件，才离线继续；取消、损坏暂存和其他错误仍终止任务。
  2. 准备完成后，在任务锁内切换到独占，同时检查已接收的实例任务和同步修改。还有操作没做完时，更新失败并保留暂存，一台实例都不关，也不取消已有操作；做完后可重试。独占期间不再接收新的实例操作。然后检查其他根程序占用和正在新建的实例，全部通过才正常关掉所有在运行的实例（同 `stop --all`，不取消新建）。请求带了 `confirmed`（用户确认过要关的实例编号，页面总是带，没有实例在跑时是空数组）时，在跑的实例里有不在这份名单上的（下载期间新开的），更新失败并保留暂存，一台实例都不关，页面再点「更新」重新确认；不带时在跑的都关。已经在路上的一次输入不拦这一步。除同版本补齐引擎文件外，暂存不比已安装版本新时，算已经是最新。
  3. 用 `host.StartOrphan` 启动根目录的 `tools\modavd.exe --root <根> --json update install --after-pid <管理器 pid> --reopen <管理器程序> --handoff-id <ID> --reopen-arg …`（输出追加到 `logs\modavd-update.log`）。命令行先持有 `.update\manager-handoff.lock`，发布带本次 ID、PID、进程创建时间和根目录身份的交接记录。管理器等它存活半秒且确认持锁（最多等 30 秒）后，任务才成功，结果 `{handoff: true, version, stopped, message}`，约 1.5 秒后管理器退出。确认交接前可以取消，命令行撤销等待并释放锁；确认后不能再取消。取消标记按本次 ID 写在结果文件旁，命令行在等管理器退出的前后都会查，管理器先取消并退出、命令行才启动时也不会换包；留下没人读的标记，超过 10 分钟的在下次正常启动时清掉。命令行等旧管理器退出，重新核对暂存指纹和版本；已有较新暂存时直接换上，不重复查远端。启动锁覆盖等待、换包和恢复，重复打开的管理器提示「正在更新」后退出（提示用 `WTSSendMessage` 交给会话里的系统进程显示，15 秒自动关，管理器不起子进程）；换包时程序映像锁还会阻止新的映射。进程异常退出后系统释放锁，遗留交接记录不阻挡下次启动。

     命令行把结果和本次随机 ID 写进 `.update\manager-results\<ID>.json`，释放启动锁，再按原来的参数（`--root`，以及 `--port`、`--no-window`、`--no-tray`、`--dev`）重新打开管理器，通过 `--update-handoff <ID>` 传递本次 ID。新管理器只读对应结果，放进 `handoff`。如果已有管理器在运行，这次启动通过 `POST /api/update/handoff/receive` 转交本次 ID。页面先用 `POST /api/update/handoff/take` 领取结果，只有领到的窗口提示，随后从服务端清掉。普通启动不读取无 ID 的旧版结果。换不上也照样重新打开，仍有效的暂存留着，下次不用重下。失败和取消会释放任务独占，允许再次操作实例。
- **Linux 整包**（`linux_package` 是 `true`）：发布的是 `ModAVD-<版本>-linux-x64.tar.gz`，由管理器自己换上，命令行只能 `status` 和 `check`。
  - 能不能更新：根目录里有 Linux x64 的 `modavd-manifest.json`，并且正在运行的管理器就是整包里的 `modavd-gui`，`can_install` 才是 `true`。否则 `updatable` 是 `false`，原因在 `not_updatable_reason` 和 `advice`，要用户手动更新；检查更新也直接返回这个原因，不联网。
  - 来源只有 GitHub：取带有整包和官方 SHA-256 的最高版本，`package_id` 由版本和摘要组成。`source` 总是 `github`。最近的发布里没有 Linux 整包时，检查照样成功：`checked` 是 `true`，`latest_version` 为空，原因在 `message`。更新代理、GitHub 下载镜像和更新通道照常可用；Mirror 酱、CDK 和 token 要有受保护的存储，Linux 上没有，设置它们回 422 `unsupported`。
  - `POST /api/update/apply` 必须带 `confirmed` 和检查到的 `package_id`，缺一个、检查还没结束或者 `package_id` 不是最近一次检查的，回 422 `not_ready`。任务里再查一次发布，内容变了就失败，要重新检查。
  - 任务先核对已安装的文件，再下载、解包、逐个核对，这时实例可以照常使用。有文件和安装时不同、整包的文件夹里有清单以外的文件，或者新版要用的名字已经被占用，就不更新，`message` 里列出这些文件（最多 10 个，更多的在 `output` 里）。然后切换到独占，检查挡住更新的程序：`modavd mcp`、别的 `modavd` 或 `modavd-gui`、不属于要关的实例的 Fishtank 窗口，以及正在新建的实例；有就失败，`message` 里写明程序名和 pid，一台实例都不关。FlutterUI 不挡更新，更新期间一直开着。都没有才关掉实例，结果 `handoff` 是 `true`，管理器退出。
  - 换上：旧管理器关掉服务以后，把清单里的文件和文件夹逐项和新的互换，再启动新的 `modavd-gui`，一分钟内等它能连接。换到一半被打断、新的管理器没启动或没有按时能连接，都会换回旧版、重新打开旧的管理器，原因在 `handoff` 和 `last_update_failure`。只动新旧清单里列出的文件，`sdk`、`avd`、`downloads`、`logs`、`mas-avd.json` 和其他文件都不动。
- 管理器装的时候不带 AUTO-MAS 的版本检查（和人用命令行装一样）。
- 开始前就拒绝、不开任务（422，Windows）：管理器不知道怎么重新打开自己（`unsupported`）；根目录没有 `tools\modavd.exe`，或者它的版本和管理器不一样（`not_ready`，旧版命令行不认这些选项）。与其他根任务冲突时回 409 `busy`；更新进入独占后，实例操作也回 409。
- macOS 原生更新由 CLI 的 `update prepare/install --package ZIP --sha256 HEX` 选择本地签名包；暂存后可离线 `install/recover`。没有兼容的 `macos-arm64` 远端资产时，检查结果为 `update_unavailable`。界面不提供安装入口。详见[macOS 更新包约定](../../docs/macos/MACOS.md)。


## 生命周期

- `ModAVD.exe`（GUI 子系统）启动服务，再用 Edge 的应用模式打开窗口：`msedge --app=<地址> --user-data-dir=%LOCALAPPDATA%\ModAVD\ui-edge2-<根目录哈希> --disable-features=msImplicitSignin,msEdgeStartupBoost --disable-sync --disable-extensions --disable-component-update`。找不到 Edge 时用默认浏览器打开。
  - 每个 ModAVD 根目录使用独立的 Edge 配置，托盘只操作该根目录的窗口。配置目录里的 `modavd-root.txt` 记着它属于哪个根目录。
  - 管理器自己的配置不登录、不同步、不加载扩展：不然 Edge 会在新配置上自动用 Windows 账户登录，同步装上用户的扩展，扩展的欢迎页再弹出一个完整的浏览器窗口。
  - 不更新 Edge 组件（`--disable-component-update`）：管理器页面用不到，不然每个根目录的配置都会各下一份，几百 MB。
  - 关掉窗口时不起「启动增强」：不然 Edge 会另起一个 `msedge --no-startup-window`，它不带 `--user-data-dir`，用的是用户自己的配置。
  - 页面声明了不用翻译（`translate="no"`），Edge 的界面语言不是中文时也不会弹「翻译此页」。
  - 0.3.0 及以前用的是 `ui-edge`，没带这些开关，可能已经登着用户的账户、同步进了收藏夹、历史、密码，所以换了新目录。
  - 新版打开窗口以后删掉旧的 `ui-edge`；各根目录共用的旧 `ui-edge2` 要 30 天没用过才删（同一台电脑上还没升级的根目录，旧版管理器还在用它，删了旧版会丢主题、视图，还要重新下载 Edge 组件），30 天内用过的只记一行日志。两者都是还有 Edge 在用（开着旧版管理器）时跳过，下次打开再删。删不掉只记日志，不影响打开。
  - 同时也删掉别的根目录留下的 `ui-edge2-<根目录哈希>`，要同时满足：`modavd-root.txt` 记的是绝对路径、和目录名的哈希对得上，这个根目录已经不存在，配置 30 天没用过（根目录可能只是在没插上的盘上），没有 Edge 在用。没有 `modavd-root.txt` 的不删，只记日志。
- 同一个根目录只开一个服务：再次双击时，把已有的窗口重新打开。
- Apple Silicon macOS 默认用系统浏览器打开；`--chrome-window` 可改为 Chrome 应用窗口，使用 `~/Library/Application Support/ModAVD/ui-chrome` 独立配置，关闭同步和扩展。Chrome 不可用时回到默认浏览器。单实例锁和状态也在该用户的 `ModAVD` 目录，目录打开操作交给 Finder；根目录可以自动从外层的 `ModAVD.app` 定位。
- Windows 上管理器在托盘里放一个图标（见下「老板键和托盘」），关掉窗口不退出，留在托盘里，直到在托盘图标的右键菜单里点「退出」：整包更新检查版本或下载时会询问是否取消本次更新并退出。拒绝或取消后 10 秒内任务仍未结束，管理器继续运行。其他任务仍等到做完再退出（有页面开着也退）。加了 `--no-tray` 或托盘图标放不成时照下面的规则。
- 窗口关掉（Edge 进程退出，或者 60 秒内没有任何事件流连着）以后，等正在跑的任务做完，服务再退出。
  - Edge 进程在启动后 10 秒内就退出：当作把窗口交给了同一配置下已在运行的 Edge，不算关窗，之后按事件流规则判断。
  - 真正关窗后，5 秒内没有事件流连着就退出（有任务先等任务做完）。
  - `--dev` 不会因为空闲退出。
  - 开着「手机访问」时不会因为关窗或空闲退出。

## 老板键和托盘

ModAVD/ModAVD#101，只有 Windows。

- 每台实例一个老板键：`InstanceInfo.boss_key`（`"Ctrl+Alt+Shift+1"`，`""` 是不要），存在 `mas-avd.json` 的 `instances.<i>.bossKey`；没写过时编号 0–9 是 Ctrl+Alt+Shift+编号（主键盘那排数字），超过 9 没有。至少带 Ctrl、Alt、Shift 中的一个，不收 Win；按键可以是数字、字母、F1–F24、Num0–Num9、Space、Insert、Delete、Home、End、PageUp、PageDown、方向键。
- 由管理器统一 `RegisterHotKey`：同一个键只注册一次，只在用它的实例里有带窗口运行着的时候注册，都关了或都是无头的就注销。每 3 秒按进程和实例文件对一遍（不走 adb），改了设置马上对一遍。注册不上的键进 `taken`，之后每轮再试，别的程序放了就注册上。
- 按下时，这个键管的实例里带窗口运行着的：有一台的窗口显示着就全部藏起来，全都藏着就全部显示（同 `modavd window <i> show|hide`，按窗口现在显不显示，不管是谁藏的）。藏着照旧渲染、照旧能截图，任务栏上没有按钮，位置大小不变。
- 托盘图标：左键单击等系统双击间隔过去后执行「打开管理器」，不再恢复藏着的实例窗口；要恢复实例窗口，仍用它的老板键。双击切换管理器窗口的隐藏和显示，保留页面状态；双击不会恢复实例窗口。同一独立 Edge 配置的所有管理器窗口一起切换，没有窗口时打开一个。右键「打开管理器」优先显示已有窗口，默认浏览器回退时双击只打开管理器。正常退出时先恢复藏着的实例窗口，再注销老板键、去掉图标。托盘「退出」会关闭当前根目录的管理器窗口；取消运行或交给命令行更新时会恢复藏着的管理器窗口。
- 实例设置里的「老板键」页：点一下再按组合，当场用 `PATCH` 保存，`boss_key_taken` 为 `true` 就提示；打开页面时用 `POST /api/boss-keys/check` 把已有的键试一次。`GET /api/boss-keys` 的 `supported` 是 `false` 时，只在 Windows 上给已有老板键的实例显示这一项。

新建或修改实例时，可以传数字预设 `resolution`（1080 或 720），也可以同时传像素宽高，如 `{"width":1600,"height":900}`。客户端先检查 `GET /api/info` 返回的 `custom_resolution` 是否为 `true`。宽高均为 160 到 4096 的偶数，宽度不小于高度。竖屏用 `orientation` 设置。只传一边或同时传预设和宽高都会报错，不写入设置。

新建默认 1920×1080。`InstanceInfo.config.resolution` 对 1920×1080 返回 1080，对 1280×720 返回 720，其他有效尺寸返回 0，具体尺寸读 `width` 和 `height`。请求不能用 0 指定预设。自定义宽高保存在实例 `modavd.toml` 的 `[emulator]` 表（`resolution`），开机前写入 `config.ini`。配置表示下次冷启动的设置。自动 DPI 在短边不超过 720 像素时为 240，超过时为 280。单独改 DPI 或方向会保留分辨率。

`dpi` 是 0（跟随分辨率，默认）或 160、240、280、320、400、480 之一，记在 `mas-avd.json` 的 `instances.<i>.dpi`，每次开机前写进 config.ini 的 `hw.lcd.density`，换分辨率时保留；`config.dpi` 是下次开机用的 DPI，`config.dpi_setting` 是设的值（0 = 跟随分辨率）。`orientation` 是 `landscape`（横屏，默认）或 `portrait`（竖屏），写进 config.ini 的 `hw.initialOrientation`。设置方向时使用横画布，已有实例保留原画布直到重新设置方向。安卓的旋转值相对于画布的自然方向。竖屏实例允许应用请求横屏，横屏实例固定方向；`config.orientation` 是当前设置。通过 API 修改的设置在下次开机生效。点击模拟器标题栏的旋转按钮（Windows 新引擎在标题栏的三点菜单里）会立即转屏，并保留原画布尺寸。

画面点击按当前截图的尺寸换算并校验。运行中改档时，`config` 表示下次开机设置，当前画面和点击坐标在重启前保持原尺寸。

### 新引擎允许给应用 root

- `InstanceInfo.next_app_root` 和任务结果都是 `AppRootStatus`。`index` 为实例编号，`setting` 为 `auto`、`on` 或 `off`，`enabled` 为按当前推荐解析后的开关值（`auto` 目前是关）。`blocked` 表示配置或本次开机未启用 KernelSU。`boot_blocked` 只表示本次开机未启用：此时关闭开关不会重启实例，授权要等带 KernelSU 开机才能清除。`manager_installed` 仅在明确执行 `app-root` 操作时按需探测；列表、实例详情、关机或无法确认时为 `null`。`settings_invalid` 表示配置文件读不出或应用 root 设置无效，此时不会自动更改授权，也不代表已关闭。`cleanup_pending` 表示清理授权和冷启动尚未全部完成，应用可能仍能使用 root。`unreadable` 表示应用 root 状态文件读不出，此时应用 root 保持原样，不能从界面关闭。经典实例、已停用的预览镜像，以及 Linux 和 macOS 上的实例没有这个对象，它们调用 `app-root` 会回 422 `unsupported`，不改设置。
- 命令行 `modavd app-root <i> on|off|auto|status --json` 返回相同字段。设置保存在 `modavd.toml` 的 `[guest]` 下，`next_app_root` 可写 `true`、`false` 或 `"auto"`。`next_kernelsu = "off"` 时开启会报 `not_ready`。
- 开启前须说明风险（页面在开关下方一直显示）。拿到 root 的应用能读写整台实例的数据，部分游戏可能查到 KernelSU 应用。运行时立即安装，关机时下次开机安装。只用校验过的随包 APK，不联网。每个应用的授权由用户在 KernelSU 管理应用中选择。
- 关闭会卸载管理应用、清除所有应用的授权并自动重启一次。关着时等下次带 KernelSU 开机再做。确认 `cleanup_pending` 已清除后再判断撤权完成。

### 补帧和超分辨率（实验）

仅 Windows 新引擎，默认关闭，只改变窗口里的画面。

- `config` 和 `PATCH /api/instances/{i}` 的 `frame_generation`、`frame_multiplier`、`super_resolution` 在下次打开窗口时生效，不算下次开机生效的改动。倍率 FSR 最多 2、XeSS 最多 4、DLSS 最多 6，超出时按最大值使用。
- `GET /api/components` 和 `components status --json` 的 `frame_generation` 为 `{"supported","runtimes":[{"id","name","version","ready","download_bytes","license_url"}]}`。`supported` 表示窗口程序有没有这个功能，为 `false` 时不要显示相关设置，命令行这时没有这个字段。
- `GET /api/components/framegen-license?id=fsr|xess|dlss` 返回 `{"license","license_sha256"}`：厂商许可协议的全文，从官方发布取。
- `POST /api/components/fetch-framegen` 接收 `{"id":"fsr"|"xess"|"dlss","accept_license":true,"license_sha256":"…"}`（后两项必填，`license_sha256` 取自上一个接口），返回根任务（`kind` 是 `framegen-fetch`，`target` 是 `id`），从厂商的官方发布下载并核对 SHA-256。结果为 `{"root","skipped","runtime"}`。
- `POST /api/components/remove-framegen` 接收 `{"id"}`，删除已下载的组件，返回 `{}`。有窗口正在使用时回 409 `busy`，什么也不删。
- `GET /api/components/framegen-capabilities` 返回 `{"capabilities":{"xess":{"available","max_multiplier"},"dlss":{…}}}`：显卡能不能用已下载的 XeSS、DLSS，以及最高倍率。首次查询要启动厂商的运行库，可能需要几十秒，之后用缓存。没有下载这两种组件时为空对象。

### KernelSU（实验）

- `kernelsu` 字段随 `GET /api/components` 和 `components status --json` 返回。`source` 记录模块是下载（`download`）、导入（`import`）还是未知（空字符串）。旧版将两种来源都记为 `import`，这类记录显示为未知。`lkm_verification` 为 `official` 时匹配当前发布钉值，为 `trusted` 时仅匹配本地记录的校验值。文件校验通过后才返回 `lkm_verification` 和 `lkm_sha256`。下载和导入作业通过结果的 `from` 标明操作。
- `POST /api/components/fetch-ksu` 返回根目录作业，从正式 Release 下载和校验全部组件。
- `POST /api/components/import-ksu` 接收 multipart 的 `file` 字段，返回根目录作业。网页导入只接受管理器固定哈希的模块。
- `POST /api/instances/{i}/ksu-install` 接收 `{}`，`POST /api/instances/{i}/ksu-uninstall` 接收 `{"purge":false}`。返回实例作业，结果有 `state`、`installed`、`ramdisk_patched` 和 `warnings`。彻底移除时，如果 `meta-overlayfs` 需要保留，返回 `state: "partial"` 和提示，之后可再次提交 `{"purge":true}` 清理保留的数据。启用失败且实例已恢复到启用前的状态时，错误带 `details.kernelsu_restored: "true"`；没有这一项不代表已恢复。
- `InstanceInfo.kernelsu` 表示已启用。`kernelsu_partial` 表示未启用，但还留有启动文件、记录或客体数据。`kernelsu_data` 表示客体里有启用时写入的 KernelSU 应用和授权数据，可用 `{"purge":true}` 清理；为 `false` 时省略，此时提交 `purge` 会失败。
- `GET /api/instances/{i}/ksu-modules` 读取开机实例的 `index` 和 `modules`。
- `POST /api/instances/{i}/ksu-modules/install` 接收 multipart 的 `file` 字段，`POST /api/instances/{i}/ksu-modules/remove` 接收 `{"id":"module_id"}`。返回实例作业。批量导入部分成功时，错误的 `details.kernelsu_written_modules` 是已写入模块 ID 的 JSON 数组字符串，可能在下次启动生效。
