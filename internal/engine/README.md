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

`create` 在无头初始化后同步关机。`start` 默认无头，拒绝 `--window`。每轮启动先固定目录、程序和端口，再依次记录 `intent`、`launching`、`bound`、`ready`。私有 ADB 服务需指向同一客体，Android 和包管理器均就绪后才发布成功。超时后可再次执行 `start` 接管。原生工作区不会派生只知道根路径的开机守护，客体自行重启后须重新执行 `start`。

`stop` 复核身份并通过脚本端口执行 `sync`，重新核对开机标识，记录 `draining` 后才发送 `emu kill`。启动器、QEMU、运行记录、锁和本轮三个端口全部释放后才删除租约。私有服务可留给同工作区的其他实例。证据不足会保留占用，不支持 `--force`。不要手动删除运行锁或租约。
