# 按键方案文档

每台实例有一份 `avd/mas_<i>.avd/modavd-keymap.json`。实例改名不改变路径，复制实例会复制这份文档。没有文件时从版本 0 开始，方案列表为空，映射关闭。

在 `modavd --root <根目录> keymap` 后接下表的操作。输入文件通过标准输入传入，编码为 UTF-8 JSON。默认输出一条 UTF-8 JSON。加上 `--json` 可使用 CLI 的标准结果结构。

| 操作 | 输入 | 输出 |
| --- | --- | --- |
| `version` | | 支持的 `schemaVersion` 和 `maxBytes` |
| `validate [--exchange]` | 实例文档，或加 `--exchange` 校验交换文件 | 校验后的对象 |
| `get <i>` | | 实例文档 |
| `save <i> --expect-revision N` | 版本号为 N 的完整草稿 | 保存后的文档 |
| `import <i> --expect-revision N` | 交换文件 | 保存后的文档，导入的方案和绑定使用新标识 |
| `replace <i> --expect-revision N --profile ID` | 仅包含一套方案的交换文件 | 保存后的文档，附旧方案备份 |
| `undo-replace <i> --expect-revision N` | | 保存后的文档，恢复旧方案 |
| `export <i> [--profile ID]` | | 包含全部或指定方案的交换文件 |

`N` 使用上次读取或成功写入返回的版本号。每次成功写入后版本号增加 1。遇到并发更新时退出码为 5，JSON 错误详情包含 `revision_conflict`。重新加载文档后再应用草稿。实例文件记录期望设置，实际生效的版本在模拟器窗口查看。

导入会创建独立副本，重名时加后缀，保留当前选择和启用状态。替换保留目标方案的标识，为绑定生成新标识，替换当前所选方案时关闭映射。撤销会提交新版本并恢复备份的方案。下一次成功写入会使用、清除或更新这份备份。

## 版本 1 字段

实例文档包含 `schemaVersion`、`revision`、`activeProfileId`、`enabled` 和 `profiles`。`activeProfileId` 为空表示未选择方案。`showHints` 和 `hintOpacity` 可省略，默认分别为 false 和 0.75。替换会写入可选的 `replacementBackup`，其中含 `profile` 和 `replacedRevision`。CLI 管理这份备份，草稿传入的备份不参与恢复。

交换文件包含 `format: "modavd-keymap"`、`schemaVersion: 1` 和非空的 `profiles` 数组，保存映射定义。原生导入接受此格式。[交换文件示例](testdata/example.modavd-keymap.json)。

每套方案包含 `id`、`name`、`viewport` 和 `bindings`。`application.packageName` 可选，用来分类。参考画面含 `displayId: 0`、以内容像素为单位的 `width` 和 `height`，以及顺时针旋转度数 `rotation`（0、90、180 或 270）。每条绑定有独立的 `id`、`trigger` 和 `action`。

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
| `joystick` | `center` 和 `radius`，与 `directional` 触发配对 |
| `systemKey` | `key` 为 `BACK` 或 `HOME` |

位置用 `[x, y]` 表示，数值在 0 到 1 之间，相对于内容画面。摇杆半径相对于内容画面的短边，大于 0 且最多为 0.5。整个圆必须在参考画面内。时长为 1 至 10000 的整数毫秒。单独轻按支持一次性动作。立即按住只支持 `hold`，并与使用同一修饰键的组合冲突。Windows 保留的组合键无效。

文件最大 8 MiB，最多 128 套方案，每套最多 256 条绑定。标识用 1 至 64 个 ASCII 字母、数字、下划线或连字符。名称最多 128 个 Unicode 字符。参考画面宽高为不超过 16384 的正整数。
