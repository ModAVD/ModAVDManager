# 按键方案文档

每台实例有一份 `avd/mas_<i>.avd/modavd-keymap.json`。实例改名不改变路径，复制实例会复制这份文档。没有文件时从版本 0 开始，方案列表为空，映射关闭。

在 `modavd --root <根目录> keymap` 后接下表的操作。输入文件通过标准输入传入，编码为 UTF-8 JSON。默认输出一条 UTF-8 JSON。加上 `--json` 可使用 CLI 的标准结果结构。

| 操作 | 输入 | 输出 |
| --- | --- | --- |
| `version` | | 支持的 `schemaVersion` 和 `maxBytes` |
| `validate [--exchange]` | 实例文档，或加 `--exchange` 校验交换文件 | 校验后的对象 |
| `get <i>` | | 实例文档 |
| `capabilities <i>` | | 协议版本 `protocol`、能力来源 `source`、可执行动作 `execute`、可编辑动作 `edit` 和可发送的客体键 `guestKeys` |
| `save <i> --expect-revision N` | 版本号为 N 的完整草稿 | 保存后的文档 |
| `import <i> --expect-revision N` | 交换文件 | 保存后的文档，导入的方案和绑定使用新标识 |
| `replace <i> --expect-revision N --profile ID` | 仅包含一套方案的交换文件 | 保存后的文档，附旧方案备份 |
| `undo-replace <i> --expect-revision N` | | 保存后的文档，恢复旧方案 |
| `export <i> [--profile ID]` | | 包含全部或指定方案的交换文件 |

`N` 使用上次读取或成功写入返回的版本号。每次成功写入后版本号增加 1。遇到并发更新时退出码为 5，JSON 错误详情包含 `revision_conflict`。重新加载文档后再应用草稿。实例文件记录期望设置，实际生效的版本在模拟器窗口查看。

导入会创建独立副本，重名时加后缀，保留当前选择和启用状态。替换保留目标方案的标识，为绑定生成新标识，替换当前所选方案时关闭映射。撤销会提交新版本，恢复原方案和替换前的启用状态。下一次成功写入会使用、清除或更新这份备份。

管理器和 CLI 启动带窗口实例时，通过 `MODAVD_KEYMAP_MANAGED_CONTEXT` 传入根目录、实例号及该实例文档的绝对路径。编辑器核对三者与当前启动参数一致后，在实例上保存。单独指定快照、启动上下文不匹配，或旧管理器未声明托管上下文时，新版模拟器仍可读取方案，并通过「另存副本」保存编辑。要直接保存到实例，请使用配套管理器重新启动该实例。

Windows 上，运行中实例的能力来自当前窗口的报告（`live`），关机时读取下次启动所用 QEMU 的 `.mdkey` 段（`offline`）。无法确定来源时返回 `unknown`。读取这两种能力记录时，管理器忽略新增的顶层字段。实例文档和交换文件仍会拒绝未知字段。新引擎只接受当前已核验窗口程序（`fishtank.exe`）的同次启动回执。管理器核对窗口记录的进程身份、回执中的 PID、创建时间、实例和文档，以及当前主窗口的协议属性。无回执或任一项不符时返回 `unknown`；关机时返回 `offline`，不给出能力声明。经典引擎与旧窗口共用的 `.mdkey` 段不能证明新引擎支持映射。若当前方案使用 Android 返回，先切换到不含返回动作的方案或停用映射，再打开新引擎窗口；新窗口确认能力后才能编辑和启用返回方案。未确认时窗口仍可打开，不改写方案。Next 在 Fishtank 编辑，管理器不另显示「按键映射…」入口；CLI/API 仍可用。损坏或无法读取的文档不会传给窗口；原因写入管理器日志，原文件保留。协议版本为 1，`execute` 和 `edit` 共用 `guestKeys`，目前为 `["ESCAPE"]` 或 `[]`。执行或编辑客体键时，对应数组须包含 `guestKey.v1`，且 `guestKeys` 中须有目标键，均区分大小写。缺少协议或键表时仍可用基础动作。

## 版本 1 字段

实例文档包含 `schemaVersion`、`revision`、`activeProfileId`、`enabled` 和 `profiles`。字段名区分大小写。`activeProfileId` 为空表示未选择方案。`showHints` 和 `hintOpacity` 可省略，默认分别为 false 和 0.75。替换会写入可选的 `replacementBackup`，其中含 `profile`、`replacedRevision` 和 `enabled`。撤销旧备份时若缺少 `enabled`，沿用当前启用状态。CLI 管理这份备份，草稿传入的备份不参与恢复。

交换文件包含 `format: "modavd-keymap"`、`schemaVersion: 1` 和非空的 `profiles` 数组，保存映射定义。原生导入接受此格式。[交换文件示例](testdata/example.modavd-keymap.json)。

每套方案包含 `id`、`name`、`viewport` 和 `bindings`。`application.packageName` 可选，用来分类。参考画面含 `displayId: 0`、以内容像素为单位的 `width` 和 `height`，以及顺时针旋转度数 `rotation`（0、90、180 或 270）。每条绑定有独立的 `id`、`trigger` 和 `action`。

管理器按实例的画布尺寸和启动方向预填新方案的参考画面。对旧版管理器创建的竖屏方案，如果模拟器提示参考画面不匹配，在窗口编辑器中点「适配当前画面」，检查控件位置后保存。参考画面需要与当前显示的实际旋转角度一致。

| 触发 `type` | 字段 |
| --- | --- |
| `button` | `device` 为 `keyboard` 或 `mouse`，`code` 为键或按钮，可选的 `modifiers` 含不重复的 `Control`、`Shift`、`Alt` |
| `modifier` | `key` 为 `Control`、`Shift` 或 `Alt`，`mode` 为单独轻按 `isolatedTap` 或立即按住 `immediateHold` |
| `directional` | `up`、`down`、`left` 和 `right` 为四个不同的普通键 |

键盘支持 `KeyA` 至 `KeyZ`、`Digit0` 至 `Digit9`、`Enter`、`Space`、`Tab`、`Escape`、`Backspace`、`ArrowUp`、`ArrowDown`、`ArrowLeft` 和 `ArrowRight`。鼠标按钮为 `MouseRight`、`MouseBack` 和 `MouseForward`。

| 动作 `type` | 字段 |
| --- | --- |
| `tap` | `point` 和 `durationMs` |
| `hold` | `point` |
| `swipe` | 不同的 `from` 和 `to`，以及 `durationMs` |
| `sequence` | 连续点按，按 `steps` 数组的顺序执行，使用 `button` 触发 |
| `joystick` | `center` 和 `radius`，与 `directional` 触发配对 |
| `ldPlayerJoystick` | `center` 和 `radius`，与 `directional` 触发配对。保留雷电默认方向盘的触点移动和松键行为。 |
| `systemKey` | `key` 为 `BACK` 或 `HOME` |
| `guestKey` | 保存和回执继续使用 `ESCAPE`：经典引擎送 Android Esc（111），新引擎送 Android 返回。`mode` 为 `pulse` 时发送一次按下和松开，为 `hold` 时跟随触发键并在取消时松开。多个 `hold` 共用同一个客体键，最后一个触发键松开时才松开客体键。保持期间触发 `pulse` 会立即松开客体键，之后松开原触发键不会再次发送松开事件。触发键限无修饰键的键盘字母、主键盘数字或空格。 |

位置用 `[x, y]` 表示，数值在 0 到 1 之间，相对于内容画面。摇杆半径相对于内容画面的短边，大于 0 且最多为 0.5。整个圆必须在参考画面内。时长为 1 至 10000 的整数毫秒。单独轻按支持一次性动作。立即按住只支持 `hold`，并与使用同一修饰键的组合冲突。Windows 保留的组合键无效。

可在 Windows 模拟器的键位编辑器中新建连续点按，也可导入包含该动作的方案文件。连续点按包含 1 到 64 个步骤，至少有一个 `tap`，总时长最多 60000 毫秒。`tap` 步骤包含 `type`、`point` 和 `durationMs`。`wait` 步骤包含 `type` 和 `durationMs`。按下触发按钮后执行一次，松开按钮后继续执行。自动重复和运行期间再次按下同一按钮会被忽略。失焦、暂停、急停、重载、打开编辑器或视口变化会取消连续点按。某一步点按时如果没有空闲触点，窗口会提示「触点已满」并停止本次连续点按。剩余步骤不会补跑，已完成的点按不会保持按下。启用含连续点按的方案需要支持 `sequence` 的 Windows 版 ModAVD。旧版管理器会拒绝包含 `sequence` 的实例文档和交换文件。

文件最大 8 MiB，最多 128 套方案，每套最多 256 条绑定。标识用 1 至 64 个 ASCII 字母、数字、下划线或连字符。名称最多 128 个 Unicode 字符。参考画面宽高为不超过 16384 的正整数。

## 导入厂商方案

在管理器中点「导入厂商方案」，默认选择雷电。选择原始 KMP 文件后点「预览转换」。向导从文件读取宽高，旋转角度固定为 0°。MuMu 仅支持预览。选取 JSON 文件后填写源画面的宽高和旋转角度。预览会列出逐项转换结果。导入使用同一份文件和参数。部分转换需要确认，导入副本默认为停用，`vendorOrigin` 会保存省略操作的编号和原因。应用包名用于分类，导入采用工作位置和 ModAVD 的提示样式。雷电受控导出验证了提示偏移会移动标签，客体触摸位置只在一个像素内变化。

在 Windows 上，也可在「读取方式」选「本机模拟器」，依次选择安装目录、源实例和方案。雷电列出所选实例记录的应用在该安装数据目录下的共享自定义 KMP。MuMu 列出属于所选安装的共享 JSON 方案，列表与源实例安装的应用无关。ModAVD 只读取宿主机上的文件。找不到安装、实例或方案时，使用「方案文件」选取原始文件。

| 文件格式 | 可转换的操作 |
| --- | --- |
| 雷电 JSON KMP | 版本字段为 0 的自定义方案，需要确切包名和旋转角度为 0 的固定横屏画面。手填宽高必须与文件相符。使用标准键盘设置时，普通字母键、主键盘数字和空格的三点原地曲线可转换为按住触摸。两点原地曲线的第一个时间字段必须为 0，第二个为 2 至 11 毫秒。 |
| 包含 `info`、`keymaps` 和 `param` 的 MuMu JSON | 可预览识别到的操作。操作行为还需在来源端验证。 |

雷电的 `ClassKeyboardPoint` 在类型为 0、四个按下与松开时长字段均为 0、未配置第二个键时，可转换为定点 `hold`。参考画面使用固定横屏，转换读取 `point` 的工作位置。此类定点操作也支持形如 `org.example.*` 的尾部包名通配。通配导入省略 `application.packageName`。在雷电的 2560×1440 探针画面中，D、空格和主键盘 1 的触摸位置与源方案相符，触点持续到松键。

定点按住和下述客体 Escape 短按引用允许 `mouseScrollType` 为 0 或 2，`cursor` 为空字符串或 `lolCursor`，`hireslatency` 为 0 或省略。提示文字、显示时长和开关可单独设置或省略。普通曲线和方向盘仍要求标准设置。

导入字母和数字时，需要确认源与目标都使用美式 QWERTY 键位。命令行选项为 `--keyboard-layout us-qwerty`。空格可直接转换。

命令行预览的 `sourceVersion` 为 `unknown`，因为文件格式不足以确定已安装的模拟器版本。固定点别名可识别并定位到目标键。按下阶段只能有 `key-down K`，松开阶段只能有 `key-up K`，两处的 K 必须指向同一份方案中唯一且可转换的普通固定点。在 24 组交叠按键对照中，雷电共用一个触点，先松开任一键就抬起。ModAVD 的独立 hold 各自持有触点，因此导入候选只保留原始固定点，别名预览标记为 `incompatible_shared_touch`。立即按松、额外动作、歧义引用和宏间调用会逐项报告。转换只读取文件。

孤立的两参数 `touch x y` 使用声明的 `size`。预览按各轴比例换算到 KMP 参考画面，显示取整后的预测落点。动态覆盖 Android 分辨率可能裁切画面，因此这个点仅表示源方案位置。缺少 `size` 的对照样本只收到了客体键。

对于同一参考尺寸内的独立三参数 `touch x y t`，预览也显示源画面落点。雷电 14.0.39.0 上，t 为 10、40、120 的样本均产生短触点。以 40 或 120 作为原生 tap 的 `durationMs` 会延长实际按住时间。省略 t 时，密集重按也没有得到经验证的原生对应设置。导入器对前者报告 `unmapped_touch_time`，对后者报告 `unmapped_tap_retrigger`，并保留同方案中可独立导入的普通键。

若按下阶段只含紧邻的 `key-down K` 和 `key-up K`，且 K 唯一指向经验证的 `SendRawKey 27` 原地曲线，导入器可生成客体键短按：经典引擎为 Escape（Android 键码 111），新引擎为 Android 返回。目标实例的 `execute` 和 `edit` 必须都含 `guestKey.v1`，且 `guestKeys` 须含 `ESCAPE`，否则该行标记为 `runtime_capability_required`。在 #402 的 19 行原件中，通用预览可导入 D、空格和 1，兼容实例还可导入 F。直接绑定 Escape 的 0 在雷电失焦后仍保持按下，与原生取消时松键的行为不同，始终标记为 `incompatible_key_cancel`。

雷电预览可标记定点、连续点按、按键引用、松键动作、多指和鼠标输入。能唯一匹配到源方案触发键的引用会显示目标行号。预览结果不包含原始宏文本。

展开「宏步骤与累计等待」可查看源行号、坐标、时间参数和引用目标。按下和松开两个阶段分别从 0 毫秒起算。每步显示此前各条 `wait` 的合计值。例如 `touch`、`wait 47`、`touch`、`wait 83`、`touch` 的三次点按分别对应 0、47、130 毫秒。实际触摸时间还受雷电设置、重按和触点占用影响。雷电 14.0.39.0 的隔离实测中，同一条 `wait 163` 前后两次触摸按下的间隔，在 `hireslatency` 为 0 时是 161–165 毫秒，省略该字段时是 226–242 毫秒。

雷电样本中，等待 12、30 或 163 毫秒的两次点按宏不会随兼容项导入。密集输入 3 到 6 次按键时，探针记录到 6 到 12 次点按，原厂保留了整批触发。ModAVD 的 `sequence` 会忽略运行期间对同一绑定的重按，失焦时停止。

在管理器中，逐项勾选接受行为差异的操作，再点「另存改写方案」。文件包含兼容项和所选改写项。每次更改选择后，若有其余操作要省略，需重新确认。另存不会写入实例。要使用文件，需另行在支持相应动作的版本中导入。旧版可能无法读取连续点按或客体按键。

只有源方案明确设置 `hireslatency=0`、目标窗口可执行和编辑 `keymap.v1`，且通过键位布局、冲突和选项检查时，才提供以下改写。

- 两个不同固定点之间等待上述时长，且 `size` 与参考画面一致时，可改写为连续点按。每次点按 2 毫秒，从中间的等待扣除 2 毫秒。坐标按各轴最后一个像素归一化，与窗口编辑器一致。
- 直接绑定 Escape 的原地曲线还需客体键能力。改写为按住客体键后，经典引擎为 Esc，新引擎为返回。窗口失焦或另一个绑定短按同一客体键时会松开。

在 #402 样本中，符合条件的实例可在 4 个兼容项之外另选 R、T、Y 和 0。全部勾选后文件含 8 项，另有 11 项省略。

在雷电 14.0.39.0 的隔离实例里，等待期间按另一个键时，第二条宏的两次点击可先完成。将多指释放后的等待缩短到 2 毫秒，下一次点击会与先前的四个触点重叠。另一次测试中，等待 800 毫秒的后续点击在窗口失焦期间仍会触发。ModAVD 在失焦时清理输入，这些宏只显示预览。

雷电探针中，单独按左、右中括号分别产生 3、4 个触点。两键重叠时，后按的键会移动双方共享的前三个触点。先松左中括号只抬起前三个触点。先松右中括号会抬起全部四个触点。两行均保留预览。

样本中引用中括号的 A、S 操作在松键时抬起触点，随后执行另一次点按。在两个宿主鼠标位置实测 Q、E 时，首个触点随鼠标位置变化。随后 Q、E 分别建立 3、4 个触点，抬起后再点击同一个固定点。这些操作均保留预览。

雷电 14.0.39.0 原生编辑器保存的默认方向盘可转换为 `ldPlayerJoystick`。源操作必须是 `ClassKeyboardDisc` 类型 0，使用默认键盘设置和四个不同的普通键。转换以源画面宽度计算物理半径，再按画面短边归一化。整个圆必须在画面内。预览会报告越界、其他模式和未知设置。共用按键的可转换操作会因冲突而省略，组合键的第二个键也参与检查。

启用含 `ldPlayerJoystick` 的方案需要支持雷电方向盘的 ModAVD 模拟器。导入副本保持未选中时，旧版模拟器可以继续使用当前的普通方案。选中含新动作的方案后，旧版模拟器会暂停映射，并提示无法读取或应用方案。

旧版管理器会拒绝包含新动作的文件，即使相应方案未被选中。只含旧动作的部分导入仍可在旧版管理器中读取，例如省略越界方向盘后只保留普通按键的方案。

添加、修改或启用含 `guestKey` 的方案需要同时支持执行和编辑目标键。缺少任一能力时，管理器拒绝写入，保留原文件和版本号。带窗口启动时只检查所启用方案的执行能力。

回退模拟器组件后，可以切换到兼容方案，或在管理器中选「不启用」并保存。停用时，管理器清空不兼容方案的选中 ID，保留原方案供导出。若旧文档已经停用却仍选中无法执行的方案，本次启动不向窗口传入按键文档，原文件保持不变。

若要回退管理器，旧版 CLI 会校验整个文档，包括未选方案和替换备份。回退前对每个含新动作的实例执行以下步骤。

1. 用新版 `keymap get <i>` 将完整文档另存为 UTF-8 JSON，保留其中的 `replacementBackup`。若要单独留存方案，用 `keymap export <i> [--profile ID]` 导出交换文件。
2. 在完整文档的副本中删除各方案的 `guestKey` 绑定或整套方案，移除 `replacementBackup`。选中旧版兼容的方案，或将 `activeProfileId` 设为空字符串、`enabled` 设为 `false`。用目标旧版 CLI 的 `keymap validate` 从标准输入校验副本。
3. 将校验通过的副本交给新版 `keymap save <i> --expect-revision N`，N 取草稿的 `revision`。用新版 `keymap get <i>` 重新读取，确认目标旧版 `keymap validate` 可以读取保存结果，再切换管理器。

在雷电 14.0.39.0 上验证了 Q、W、空格、1 和 2 的三点原地按住映射。原生编辑器保存的两点样本中，Y 的第二个时间字段为 2 毫秒，J 和 U 为 7 毫秒，I 为 11 毫秒。这些键均按实际按键时长保持触点。两点转换使用这些样本的最小值和最大值作为范围。

命令行从标准输入读取源文件。`preview-import` 省略实例号时按通用动作预览。指定实例号会检查运行中的窗口，关机时检查下次启动所用的组件。可用 `keymap capabilities <i>` 查看结果。导入时使用同一份文件和选项，将实例预览的 `candidateHash` 填入 `CANDIDATE`。若组件变化使候选方案改变，请重新预览。管理器向导会自动传入该值。命令行导入厂商文件时省略 `--candidate-hash`，只会导入通用动作。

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
