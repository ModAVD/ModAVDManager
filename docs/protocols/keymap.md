# 按键方案文档

**简体中文** | [English](keymap.en.md)

[按键方案实现与窗口集成](../../internal/keymap/README.md) · [命令行参考](../zh/cli.md)

每台实例的按键方案保存在实例目录下的 `modavd-keymap.json`，默认路径为 `avd/mas_<i>.avd/modavd-keymap.json`。实例改名不改变路径，复制实例会复制这份文档。没有文件时从版本 0 开始，方案列表为空，映射关闭。

## 命令行操作

在 `modavd --root <根目录> keymap` 后接下表的操作。从标准输入传入 UTF-8 JSON，单条雷电宏使用 UTF-8 纯文本。默认输出一条 UTF-8 JSON。加上 `--json` 可使用 CLI 的标准结果结构。

| 操作 | 输入 | 输出 |
| --- | --- | --- |
| `version` | | 默认 `schemaVersion`、最高 `maxSchemaVersion` 和 `maxBytes` |
| `preview-ldplayer-macro` | 单条雷电宏的 UTF-8 文本，最多 64 KiB | 只读报告，保留原行号、按下和松开阶段、累计等待与引用问题 |
| `validate [--exchange]` | 实例文档，或加 `--exchange` 校验交换文件 | 校验后的对象 |
| `get <i>` | | 实例文档 |
| `capabilities <i>` | | 协议版本 `protocol`、能力来源 `source`、可执行动作 `execute`、可编辑动作 `edit` 和可发送的客体键 `guestKeys` |
| `save <i> --expect-revision N [--upgrade-v2]` | 版本号为 N 的完整草稿 | 保存后的文档 |
| `import <i> --expect-revision N [--upgrade-v2]` | 交换文件 | 保存后的文档，导入的方案和绑定使用新标识 |
| `replace <i> --expect-revision N --profile ID [--upgrade-v2]` | 仅包含一套方案的交换文件 | 保存后的文档，附旧方案备份 |
| `undo-replace <i> --expect-revision N` | | 保存后的文档，恢复旧方案 |
| `restore-v1 <i> --expect-revision N [--disable-mapping]` | | 备份当前 v2，恢复升级前的 v1 并增加版本号 |
| `export <i> [--profile ID]` | | 全部方案和宏，或指定方案及它用到的宏 |
| `export <i> --macro ID` 或 `--macros` | | 单个或所有宏的独立交换文件 |
| `macro-backups <i>` | | 回退前的 v2 备份版本号，从新到旧 |
| `export <i> --macros --backup-revision R` | | 从版本 R 的备份导出宏库，改用 `--macro ID` 可只导出一个宏 |

`N` 使用上次读取或成功写入返回的版本号。每次成功写入后版本号增加 1。遇到并发更新时退出码为 5，JSON 错误详情包含 `revision_conflict`。重新加载文档后再应用草稿。实例文件记录期望设置，实际生效的版本在模拟器窗口查看。

导入会创建独立副本，重名时加后缀，保留当前选择和启用状态。替换保留目标方案的标识，为绑定生成新标识，替换当前所选方案时关闭映射。撤销会提交新版本，恢复原方案和替换前的启用状态。下一次成功写入会使用、清除或更新这份备份。

## 能力声明

读取 `keymap capabilities <i>` 的 `source` 字段判断能力来源。运行中的窗口报告为 `live`。关机时返回 `offline`，经典引擎读取待启动组件的能力，Next 不声明能力。无法确认时返回 `unknown`。能力记录允许新增顶层字段，实例文档和交换文件会拒绝未知字段。

协议版本为 1，`execute` 和 `edit` 共用 `guestKeys`，目前为 `["ESCAPE"]` 或 `[]`。执行或编辑客体键时，对应数组须包含 `guestKey.v1`，且 `guestKeys` 中须有目标键，均区分大小写。缺少协议或键表时仍可用基础动作。

## 版本 1 字段

实例文档包含 `schemaVersion`、`revision`、`activeProfileId`、`enabled` 和 `profiles`。字段名区分大小写。`activeProfileId` 为空表示未选择方案。`showHints` 和 `hintOpacity` 可省略，默认分别为 false 和 0.75。替换会写入可选的 `replacementBackup`，其中含 `profile`、`replacedRevision` 和 `enabled`。撤销旧备份时若缺少 `enabled`，沿用当前启用状态。CLI 管理这份备份，草稿传入的备份不参与恢复。

交换文件包含 `format: "modavd-keymap"`、`schemaVersion: 1` 和非空的 `profiles` 数组，保存映射定义。原生导入接受此格式。[交换文件示例](../../internal/keymap/testdata/example.modavd-keymap.json)。

每套方案包含 `id`、`name`、`viewport` 和 `bindings`。`application.packageName` 可选，用来分类。参考画面含 `displayId: 0`、以内容像素为单位的 `width` 和 `height`，以及顺时针旋转度数 `rotation`（0、90、180 或 270）。每条绑定有独立的 `id`、`trigger` 和 `action`。

管理器按实例的画布尺寸和启动方向预填新方案的参考画面。对旧版管理器创建的竖屏方案，如果模拟器提示参考画面不匹配，在窗口编辑器中点「适配当前画面」，检查控件位置后保存。参考画面需要与当前显示的实际旋转角度一致。

| 触发 `type` | 字段 |
| --- | --- |
| `button` | `device` 为 `keyboard` 或 `mouse`，`code` 为键或按钮，可选的 `modifiers` 含不重复的 `Control`、`Shift`、`Alt` |
| `modifier` | `key` 为 `Control`、`Shift` 或 `Alt`，`mode` 为单独轻按 `isolatedTap` 或立即按住 `immediateHold` |
| `directional` | `up`、`down`、`left` 和 `right` 为四个不同的普通键 |

键盘支持 `KeyA` 至 `KeyZ`、`Digit0` 至 `Digit9`、`Enter`、`Space`、`Tab`、`Escape`、`Backspace`、`ArrowUp`、`ArrowDown`、`ArrowLeft` 和 `ArrowRight`。鼠标按钮为 `MouseRight`、`MouseBack` 和 `MouseForward`。

配套的 Windows 新引擎窗口还支持以下物理键位。

- 功能键 `F1` 至 `F24`。单按 F11 切换全屏，绑定 F11 时要加修饰键。Alt+F4 和 Ctrl+Alt+Delete 留给系统。
- 编辑与导航键 `Insert`、`Delete`、`Home`、`End`、`PageUp`、`PageDown`。
- 小键盘 `Numpad0` 至 `Numpad9`、`NumpadAdd`、`NumpadSubtract`、`NumpadMultiply`、`NumpadDivide`、`NumpadDecimal`、`NumpadEnter`。小键盘与主键盘、独立方向键分开绑定。
- 标点键 `Minus`、`Equal`、`BracketLeft`、`BracketRight`、`Backslash`、`IntlBackslash`、`Semicolon`、`Quote`、`Backquote`、`Comma`、`Period`、`Slash`。按美式键盘位置标注，不随输入法切换。
- 鼠标中键 `MouseMiddle`，按下滚轮触发。

使用这些键位的方案需要窗口在 `execute` 中声明 `keymap.v1` 和 `extendedKeys.v1`。新增、修改或启用还要在 `edit` 中声明这两项。没有配套窗口时可停用或导出方案。

滚轮上下滚动使用鼠标按钮代码 `MouseWheelUp` 和 `MouseWheelDown`，每格触发一次。点按会排队，进行中的滑动忽略新的触发，宏按重入设置执行。滚轮不能绑定按住、方向技能、按住循环或两段宏。未绑定的方向保留原有行为。编辑和执行滚轮映射及方向技能需要在 `keymap.v1` 之外声明 `wheelAim.v1`。瞄准时鼠标离开画面会保留最后的方向。

| 动作 `type` | 字段 |
| --- | --- |
| `tap` | `point` 和 `durationMs` |
| `hold` | `point` |
| `swipe` | 不同的 `from` 和 `to`，以及 `durationMs` |
| `swipeToCursor` | 固定起点 `from` 和 `durationMs`，不含 `to`。仅支持 `button` 触发。 |
| `aim` | 用 `button` 触发。按住后从 `center` 跟随鼠标瞄准，松开施放。`radius` 是半径占画面短边的比例。 |
| `sequence` | 连续点按，按 `steps` 数组的顺序执行，使用 `button` 触发 |
| `joystick` | `center` 和 `radius`，与 `directional` 触发配对 |
| `ldPlayerJoystick` | `center` 和 `radius`，与 `directional` 触发配对。保留雷电默认方向盘的触点移动和松键行为。 |
| `systemKey` | `key` 为 `BACK` 或 `HOME` |
| `guestKey` | 保存和回执继续使用 `ESCAPE`：经典引擎送 Android Esc（111），新引擎送 Android 返回。`mode` 为 `pulse` 时发送一次按下和松开，为 `hold` 时跟随触发键并在取消时松开。多个 `hold` 共用同一个客体键，最后一个触发键松开时才松开客体键。保持期间触发 `pulse` 会立即松开客体键，之后松开原触发键不会再次发送松开事件。触发键限无修饰键的键盘字母、主键盘数字或空格。 |

位置用 `[x, y]` 表示，数值在 0 到 1 之间，相对于内容画面。摇杆半径相对于内容画面的短边，大于 0 且最多为 0.5。整个圆必须在参考画面内。时长为 1 至 10000 的整数毫秒。单独轻按支持 `tap`、`swipe` 和 `systemKey`。立即按住支持 `hold` 和 v2 按住循环宏，并与使用同一修饰键的组合冲突。Windows 保留的组合键无效。

「滑动到鼠标位置」在主键或鼠标按钮按下时记录一次鼠标在安卓画面内的位置。从 `from` 滑到该点后自动抬起，途中移动鼠标不改变终点。鼠标在画面外、黑边上或与起点重合时不发送触摸。可搭配修饰键，不能只绑定修饰键。示例动作为 `{"type":"swipeToCursor","from":[0.25,0.5],"durationMs":250}`。

此动作适用于 v1 和 v2 方案，不用于宏步骤。添加、修改或启用含此动作的方案需要配套的 Windows 新引擎窗口。能力报告须为 `protocol=1`、`source=live`，带 `runtime`，且 `execute` 和 `edit` 均含 `keymap.v1` 和 `swipeToCursor.v1`。离线时仍可导出或停用方案。

可在 Windows 模拟器的键位编辑器中新建连续点按，也可导入包含该动作的方案文件。连续点按包含 1 到 64 个步骤，至少有一个 `tap`，总时长最多 60000 毫秒。`tap` 步骤包含 `type`、`point` 和 `durationMs`。`wait` 步骤包含 `type` 和 `durationMs`。按下触发按钮后执行一次，松开按钮后继续执行。自动重复和运行期间再次按下同一按钮会被忽略。失焦、暂停、急停、重载、打开编辑器或视口变化会取消连续点按。某一步点按时如果没有空闲触点，窗口会提示「触点已满」并停止本次连续点按。剩余步骤不会补跑，已完成的点按不会保持按下。启用含连续点按的方案需要支持 `sequence` 的 Windows 版 ModAVD。旧版管理器会拒绝包含 `sequence` 的实例文档和交换文件。

文件最大 8 MiB，最多 128 套方案，每套最多 256 条绑定。标识用 1 至 64 个 ASCII 字母、数字、下划线或连字符。名称最多 128 个 Unicode 字符。参考画面宽高为不超过 16384 的正整数。

## 版本 2 的原生宏

- [双指示例](../../internal/keymap/testdata/two-fingers.modavd-macro.json) 使用 `format=modavd-macro`、`schemaVersion=2` 和非空的 `macros` 数组。0 和 40 毫秒分别按下两指，120 和 160 毫秒依次松开。可用 `validate --exchange` 校验。
- v2 实例文档和 `modavd-keymap` 交换文件都要求 `macros` 数组，最多 128 个宏。触发类型为 `button` 或 `modifier`，动作形如 `{"type":"macroRef","macroId":"two-fingers"}`。引用必须能在同一份文件内解析，且两个 `viewport` 完全相同。导入独立宏不会自动绑定。
- 宏需要 `id`、`name`、`viewport`、`mode`、`reentry` 和 `onPress`。每个阶段至少有一次触摸或系统按键动作。每个宏合计最多 256 步，一轮的定时步骤合计最多 60 秒。失焦、暂停、断线、急停或切换方案会中止执行并抬起触点。
- 运行中重按默认忽略（`reentry=ignore`）。只有单次宏可设为 `restart`，重按时先松开本次触点，从第一步开始，不排队。键盘自动重复不会重启或切换循环。
- `mode=holdLoop` 按住时循环，松开主键或组合所需的任一修饰键就停止。`mode=toggleLoop` 再按一次停止。两者不带 `onRelease`，必须设置 `loopIntervalMs`（20～10000 毫秒），从本轮实际结束起算。可选 `loopCount`（1～10000 轮，含第一轮）或 `loopDurationMs`（1～86400000 毫秒，含间隔，到时立即停止并抬起触点），只能选一个。都省略时由按键或急停控制。
- 单独绑定 Ctrl、Shift 或 Alt 时，按住循环用 `immediateHold`，不能与使用同一修饰键的组合共存。单次宏和切换循环用 `isolatedTap`。两段宏只能绑定普通键或鼠标按钮。
- `{"op":"systemKey","key":"BACK"}` 和 `{"op":"systemKey","key":"HOME"}` 发送安卓返回和主页短按。指令文本写成 `systemKey BACK` 或 `systemKey HOME`。导航前必须松开当前宏的全部指位。窗口会结束其他映射输入，当前宏继续执行后续步骤。
- 单次宏 `mode=once` 只有按下阶段，松键后仍执行到结束。[两段宏](../../internal/keymap/testdata/press-release.modavd-macro.json) 使用 `mode=pressRelease` 并增加 `onRelease`。点「添加松开阶段」可为当前宏添加这一段，两个阶段分别编辑和预演。正常松键时丢弃尚未执行的按下步骤，先抬起本次触点，再从空指位开始松开阶段。取消时只抬起，不补发松开动作。
- `tap`、`hold` 使用 `slot`、`point`、`durationMs`，`swipe` 将位置换为不同的 `from`、`to`，坐标均归一化到 0 到 1。`wait` 只带时长。每个定时步骤为 1 到 10000 毫秒，合计最多 60000 毫秒，用户实际持键的等待时间不计入。
- `touchDown`、`touchMove` 使用 `slot` 和 `point`。`touchUp` 只带 `slot`。`releaseMacroTouches` 无参数，只释放本次宏的触点。指位 0 到 7 可同时按下，移动或抬起前至少保持 1 毫秒。仅两段宏的按下阶段可留有触点等待松键，其他阶段结束时须松开全部触点。

离线或保存冲突时可在宏编辑器中用「导出全部草稿」保留所有方案、宏和绑定。「导出所选宏」只包含这个宏。「从其他实例复制」按来源版本取一套方案，导入时重建方案、绑定及宏标识，保留副本内部的共享引用。替换后立即撤销会同时移除本次新增的宏。单独导出不引用宏的方案仍得到 v1 文件。

首次保存 v2 需要确认升级。CLI 在 `save`、原生 `import` 或 `replace` 后加 `--upgrade-v2`。新增、修改或启用宏需要配对的新引擎窗口在 `execute` 和 `edit` 中都报告 `keymap.v2` 和 `macro.once.v2`。循环、重按重启、宏内系统按键及单独修饰键绑定还要求两处都包含 `macro.controls.v2`。两段宏还要求两处都包含 `macro.pressRelease.v2`。旧组件无法读取 v2。仅使用 v1 不会触发升级。

升级前在同目录保存 `modavd-keymap.json.v1-rN.json`，其中 N 是原修订号。用「恢复升级前的方案」或 `restore-v1` 恢复升级前的完整快照时，会先保存当前 `modavd-keymap.json.v2-rN.json`。备份失败时保留当前文档。这些备份是实例快照，分享方案请使用导出功能。

回退后，在「按键映射 → 宏 → 宏编辑器 → 从备份取回」中选择备份和需要的宏。取回的宏会作为独立副本加入草稿，保留当前方案和按键绑定。关机时可以预演或导出。保存到 v1 实例时仍需打开配套窗口并确认备份升级。命令行可用 `macro-backups` 列出备份，再用 `export` 取回宏，按需将导出结果交给 `import`。宏库为空时，导出的方案使用 v1 格式。

如果当前窗口无法确认备份中的客体 Esc 或「滑动到鼠标位置」操作，可以取消并打开配套窗口后重试，也可以选择「停用并恢复」（命令行加 `--disable-mapping`）。后者保留原方案和绑定，清空启用选择。撤销替换也不会自动启用映射。再次启用仍需窗口确认能力。

## 操作录制

在管理器的「按键映射」中打开「操作录制」可离线编辑。可以修改间隔和坐标、裁剪完整手势，或追加参考画面相同的录制。删除按下或抬起事件会删除该指位的整段手势。编辑和导入后需保存录制库。复制到其他实例会立即写入目标实例，保留已有录制。单条和整库均可导出为 `.modavd-record.json`。导出为单次宏按原始时间转换，不带倍速和循环。超过 256 步、60 秒或不符合宏规则时无法转换。

Windows 新引擎窗口和管理器都需要更新。管理器在启动时声明 `recordings.v1`。转宏时，同一毫秒内触摸按移动、抬起、按下的顺序执行，无法保留原顺序时需先调整间隔。在窗口标题栏的更多菜单打开「操作录制」，点「开始录制」。在安卓画面上操作，标题栏可暂停或继续。点击带对勾的结束按钮，输入名称并保存。「急停」会同时停止录制、回放和按键映射，需在「按键映射」中解除。选择脚本可回放、修改回放设置或删除。切换脚本或关闭时会提示是否放弃修改。可以用未保存的设置试播，已保存的脚本保持不变。未保存的录制只保留在当前窗口内，关闭窗口前请先保存。

- 录制主屏触摸、鼠标左键模拟的触摸、按键映射产生的触点以及返回和主页短按。记录的是发往安卓的动作，不保存宿主键码或输入的文字。暂停录制时补齐抬起事件，暂停期间的操作仍送给安卓。进入已识别的文字输入状态、失焦、旋转或打开映射编辑器会中断录制或回放。
- 回放前先检查方向和宽高比，切换应用、手动导航或再次输入可中断回放。请先回到录制时的起始画面。回放不识别应用内容。暂停回放时抬起触点，继续时在原位置重新按下。
- 每个实例在自己的 `modavd-recordings/library.json` 中保存最多 128 条录制，整个库上限 8 MiB。命令 `keymap recordings <i>` 读取完整录制库，`keymap save-recordings <i> --expect-revision N` 从标准输入保存完整录制库。必须保留刚读取的 `revision`，版本冲突时重新读取后再修改。写入不触发回放，不修改按键方案。
- 文件包含 `format="modavd-record"`、`schemaVersion=1`、`revision` 和 `recordings`。每条录制含 `id`、`name`、`viewport`、`playback` 和 `events`。每条最多 60000 个事件、1 小时，`atMs` 是从开始计的非递减毫秒数。触摸的 `op` 为 `touchDown`、`touchMove` 或 `touchUp`，带 0 到 7 的 `slot` 和归一化 `point`，每次按下都要配对抬起。导航使用 `systemKey` 和 `key`（`BACK`、`HOME`）。
- `playback.speed` 为 0.5 到 4，`loopIntervalMs` 为 20 到 60000。按次数时 `loopMode=count`，设 `loopCount`（1 到 10000）。按时长时用 `duration` 和 `loopDurationMs`（1 到 86400000）。手动停止用 `manual`，无需指定次数和时长。

## 导入厂商方案

在管理器中点「按键映射 → 从其他模拟器导入」。页面列出此电脑上的雷电和 MuMu 实例，也可以选择方案文件；选定后立即读取，并显示可导入的按键数和将跳过的按键。雷电方案的宽高取自文件，旋转角度固定为 0°。MuMu 仅支持预览：点「转换详情」，填写源画面的宽高和旋转角度。「转换详情」列出逐项转换结果。导入使用同一份文件和参数。导入副本默认为停用，`vendorOrigin` 会保存省略操作的编号和原因。应用包名用于分类，导入采用工作位置和 ModAVD 的提示样式。雷电受控导出验证了提示偏移会移动标签，客体触摸位置只在一个像素内变化。

在 Windows 上选择来源实例后，再选择它的方案。雷电列出所选实例记录的应用在该安装数据目录下的共享自定义 KMP。MuMu 列出属于所选安装的共享 JSON 方案，列表与源实例安装的应用无关。ModAVD 只读取宿主机上的文件。找不到安装、实例或方案时，使用「选择方案文件…」选取原始文件。

| 文件格式 | 可转换的操作 |
| --- | --- |
| 雷电 JSON KMP | 版本字段为 0 的自定义方案，需要确切包名和旋转角度为 0 的固定横屏画面。手填宽高必须与文件相符。使用标准键盘设置时，普通字母键、主键盘数字和空格的三点原地曲线可转换为按住触摸。两点原地曲线的第一个时间字段必须为 0，第二个为 2 至 11 毫秒。 |
| 包含 `info`、`keymaps` 和 `param` 的 MuMu JSON | 可预览识别到的操作。操作行为还需在来源端验证。 |

雷电的 `ClassKeyboardPoint` 在类型为 0、四个按下与松开时长字段均为 0、未配置第二个键时，可转换为定点 `hold`。参考画面使用固定横屏，转换读取 `point` 的工作位置。此类定点操作也支持形如 `org.example.*` 的尾部包名通配。通配导入省略 `application.packageName`。在雷电的 2560×1440 探针画面中，D、空格和主键盘 1 的触摸位置与源方案相符，触点持续到松键。

定点按住和下述客体 Escape 短按引用允许 `mouseScrollType` 为 0 或 2，`cursor` 为空字符串或 `lolCursor`，`hireslatency` 为 0 或省略。提示文字、显示时长和开关可单独设置或省略。普通曲线和方向盘仍要求标准设置。

导入字母和数字时，需要确认源与目标都使用美式 QWERTY 键位，并开启「使用美式键盘布局」。命令行选项为 `--keyboard-layout us-qwerty`。空格可直接转换。

命令行预览的 `sourceVersion` 为 `unknown`，因为文件格式不足以确定已安装的模拟器版本。固定点别名可识别并定位到目标键。按下阶段只能有 `key-down K`，松开阶段只能有 `key-up K`，两处的 K 必须指向同一份方案中唯一且可转换的普通固定点。在 24 组交叠按键对照中，雷电共用一个触点，先松开任一键就抬起。ModAVD 的独立 hold 各自持有触点，因此导入候选只保留原始固定点，别名预览标记为 `incompatible_shared_touch`。立即按松、额外动作、歧义引用和宏间调用会逐项报告。转换只读取文件。

孤立的两参数 `touch x y` 使用声明的 `size`。预览按各轴比例换算到 KMP 参考画面，显示取整后的预测落点。动态覆盖 Android 分辨率可能裁切画面，因此这个点仅表示源方案位置。缺少 `size` 的对照样本只收到了客体键。

对于同一参考尺寸内的独立三参数 `touch x y t`，预览也显示源画面落点。雷电 14.0.39.0 上，t 为 10、40、120 的样本均产生短触点。以 40 或 120 作为原生 tap 的 `durationMs` 会延长实际按住时间。省略 t 时，密集重按也没有得到经验证的原生对应设置。导入器对前者报告 `unmapped_touch_time`，对后者报告 `unmapped_tap_retrigger`，并保留同方案中可独立导入的普通键。

若按下阶段只含紧邻的 `key-down K` 和 `key-up K`，且 K 唯一指向经验证的 `SendRawKey 27` 原地曲线，经典引擎可将它转换为短按客体 Esc（Android 键码 111）。新引擎会执行 Android 返回，预览标记为 `incompatible_key_output`，只能确认差异后另存改写。目标实例的 `execute` 和 `edit` 必须都含 `guestKey.v1`，且 `guestKeys` 须含 `ESCAPE`，否则该行标记为 `runtime_capability_required`。在 #402 的 19 行原件中，通用预览可导入 D、空格和 1，兼容的经典实例还可导入 F。直接绑定 Escape 的 0 在雷电失焦后仍保持按下，与原生取消时松键的行为不同，始终标记为 `incompatible_key_cancel`。

雷电预览可标记定点、连续点按、按键引用、松键动作、多指和鼠标输入。能唯一匹配到源方案触发键的引用会显示目标行号。预览结果不包含原始宏文本。

展开「宏步骤与累计等待」可查看源行号、坐标、时间参数和引用目标。按下和松开两个阶段分别从 0 毫秒起算。每步显示此前各条 `wait` 的合计值。例如 `touch`、`wait 47`、`touch`、`wait 83`、`touch` 的三次点按分别对应 0、47、130 毫秒。实际触摸时间还受雷电设置、重按和触点占用影响。雷电 14.0.39.0 的隔离实测中，同一条 `wait 163` 前后两次触摸按下的间隔，在 `hireslatency` 为 0 时是 161–165 毫秒，省略该字段时是 226–242 毫秒。

雷电样本中，等待 12、30 或 163 毫秒的两次点按宏不会随兼容项导入。密集输入 3 到 6 次按键时，探针记录到 6 到 12 次点按，原厂保留了整批触发。ModAVD 的 `sequence` 会忽略运行期间对同一绑定的重按，失焦时停止。

在管理器的「转换详情」中，逐项勾选接受行为差异的操作，再点「另存改写方案」。文件包含兼容项和所选改写项。每次更改选择后，若有其余操作要省略，需重新确认。另存不会写入实例。配对窗口支持单次宏时，也可以仅另存勾选的连续点按宏，省略计数包括原本可直接导入的按键。该文件不带绑定，执行中忽略重按。要使用文件，需另行在支持相应动作的版本中导入。旧版可能无法读取连续点按或客体按键。

只有源方案明确设置 `hireslatency=0`、目标窗口可执行和编辑 `keymap.v1`，且通过键位布局、冲突和选项检查时，才提供以下改写。

- 两个不同固定点之间等待上述时长，且 `size` 与参考画面一致时，可改写为连续点按。每次点按 2 毫秒，从中间的等待扣除 2 毫秒。坐标按各轴最后一个像素归一化，与窗口编辑器一致。
- 直接绑定 Escape 的原地曲线还需客体键能力。改写为按住客体键后，经典引擎为 Esc，新引擎为返回。窗口失焦或另一个绑定短按同一客体键时会松开。
- 新引擎中，引用上述曲线的短按 Esc 还需客体键能力。确认改写为短按 Android 返回后才会写入另存的文件。

按 #402 样本的结构，满足上述条件时，经典引擎可直接导入 4 项，另选 R、T、Y 和 0。新引擎可直接导入 3 项，F 也需要单独确认。全部勾选后文件含 8 项，另有 11 项省略。

雷电 14.0.39.0 原生编辑器保存的默认方向盘可转换为 `ldPlayerJoystick`。源操作必须是 `ClassKeyboardDisc` 类型 0，使用默认键盘设置和四个不同的普通键。转换以源画面宽度计算物理半径，再按画面短边归一化。整个圆必须在画面内。预览会报告越界、其他模式和未知设置。共用按键的可转换操作会因冲突而省略，组合键的第二个键也参与检查。

启用含 `ldPlayerJoystick` 的方案需要支持雷电方向盘的 ModAVD 模拟器。导入副本保持未选中时，旧版模拟器可以继续使用当前的普通方案。选中含新动作的方案后，旧版模拟器会暂停映射，并提示无法读取或应用方案。

旧版管理器会拒绝包含新动作的文件，即使相应方案未被选中。只含旧动作的部分导入仍可在旧版管理器中读取，例如省略越界方向盘后只保留普通按键的方案。

添加、修改或启用含 `guestKey` 的方案需要同时支持执行和编辑目标键。缺少任一能力时，管理器拒绝写入，保留原文件和版本号。带窗口启动时只检查所启用方案的执行能力。

回退模拟器组件后，可以切换到兼容方案，或在管理器中选「不启用」。停用时，管理器清空不兼容方案的选中 ID，保留原方案供导出。若旧文档已经停用却仍选中无法执行的方案，本次启动不向窗口传入按键文档，原文件保持不变。

若要回退管理器，旧版 CLI 会校验整个文档，包括未选方案和替换备份。回退前对每个含新动作的实例执行以下步骤。

1. 用新版 `keymap get <i>` 将完整文档另存为 UTF-8 JSON，保留其中的 `replacementBackup`。若要单独留存方案，用 `keymap export <i> [--profile ID]` 导出交换文件。
2. 在完整文档的副本中删除旧版不支持的绑定（如 `guestKey`、`swipeToCursor`）或整套方案，移除 `replacementBackup`。选中旧版兼容的方案，或将 `activeProfileId` 设为空字符串、`enabled` 设为 `false`。用目标旧版 CLI 的 `keymap validate` 从标准输入校验副本。
3. 将校验通过的副本交给新版 `keymap save <i> --expect-revision N`，N 取草稿的 `revision`。用新版 `keymap get <i>` 重新读取，确认目标旧版 `keymap validate` 可以读取保存结果，再切换管理器。

命令行从标准输入读取源文件。`preview-import` 省略实例号时按通用动作预览。指定实例号会检查运行中的窗口，关机时检查下次启动所用的组件。可用 `keymap capabilities <i>` 查看结果。导入时使用同一份文件和选项，将实例预览的 `candidateHash` 填入 `CANDIDATE`。若组件变化使候选方案改变，请重新预览。使用 Next 时，即使只改了省略行或重开了窗口，也要重新预览。管理器向导会自动传入该值。命令行导入厂商文件时省略 `--candidate-hash`，只会导入通用动作。

两个例子都假定目标实例的当前修订号为 0。执行前用 `keymap get 1` 核对并替换 `--expect-revision` 的值。

```text
modavd keymap preview-import 1 --vendor ldplayer --rotation 0 --keyboard-layout us-qwerty
modavd keymap import 1 --expect-revision 0 --vendor ldplayer --candidate-hash CANDIDATE --rotation 0 --keyboard-layout us-qwerty --allow-partial
```

从本机安装导入时，依次获取安装、实例和方案。下例将源实例 2 的雷电方案导入 ModAVD 实例 1。

```text
modavd keymap sources --vendor ldplayer
modavd keymap sources --vendor ldplayer --source-install INSTALL
modavd keymap sources --vendor ldplayer --source-install INSTALL --source-index 2
modavd keymap preview-import 1 --vendor ldplayer --source-install INSTALL --source-index 2 --source-file FILE --rotation 0 --keyboard-layout us-qwerty
modavd keymap import 1 --expect-revision 0 --vendor ldplayer --candidate-hash CANDIDATE --source-install INSTALL --source-index 2 --source-file FILE --source-hash HASH --rotation 0 --keyboard-layout us-qwerty --allow-partial
```

`INSTALL` 和 `FILE` 使用相应查询返回的 `id`，`HASH` 使用预览返回的 `sourceHash`。预览后源文件有变更时，重新预览再导入。
