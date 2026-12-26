# ModAVDManager 文档

**简体中文** | [English](../en/README.md) · [返回首页](../../README.md)

本目录按使用场景组织文档。如果你第一次接触 ModAVDManager，建议先阅读[项目首页](../../README.md)。

命令行、MCP、HTTP 接口和 `modavd.toml` 的参考，以及构建和测试说明都写在本仓库，和代码在同一个 PR 里更新。图形界面的操作教程在 [ModAVD 文档站](https://modavd.github.io/guide/manager)。

## 快速入门

- **Windows 用户**：下载整包后，先看[图形管理器（Windows）](manager.md#windows)，首次使用按[补全 Google 组件](maintenance.md#补全-google-组件)准备运行环境。
- **macOS (Apple Silicon，开发中)**：没有可下载的整包，按 [macOS 指南](macos.md)自己[准备根目录](macos.md#准备根目录)。
- **Linux x64（实验性）用户**：按 [Linux x64 指南](linux.md) 下载管理器或[从源码构建](linux.md#构建)，再[准备 Next 和 SDK](linux.md#准备根目录和-sdk)。
- **使用独立包试用新版本**：按[单独下载与哈希](maintenance.md#单独下载与哈希)核对校验和，并用 `--root` 或 `MODAVD_ROOT` 指向整包根目录。

## 日常管理实例

- **创建、启动和迁移**：
  - [命令行：实例生命周期](cli.md#实例生命周期) · [开关机和启动应用](cli.md#开关机和启动应用) · [启动游戏并等待退出](cli.md#play)
  - [从模拟器或经典实例导入游戏](manager.md#导入游戏)
- **配置实例**：
  - [显示：分辨率、DPI 和方向](instances.md#分辨率和-dpi) · [资源档位（经典引擎与新引擎）](instances.md#cpu内存和帧率)
  - [数据盘模式与容量](instances.md#数据盘) · [声音](instances.md#声音) · [应用保活](instances.md#应用保活)
  - [按应用走代理](instances.md#按应用走代理) · [语言和时区（Windows）](instances.md#语言和时区windows)
- **窗口与便捷操作**：
  - [老板键与系统托盘（Windows）](manager.md#老板键和托盘)
  - [启动参数与桌面快捷方式](manager.md#本地服务和启动参数)
- **兼容与扩展功能**：
  - [arm64 执行桥与安装器恢复](instances.md#arm64-执行桥) · [报告 GLES 3.2（实验）](instances.md#报告-gles-32)
  - [Google Play 商店](maintenance.md#google-play-商店) · [KernelSU（实验）](maintenance.md#kernelsu实验) · [新引擎应用 Root](instances.md#应用-root新引擎)

## 自动化与 AI 接入

- **脚本集成**：[命令行参考](cli.md) · [机读输出与契约](cli.md#机读输出与状态契约) · [退出码与错误码](cli.md#退出码与错误码)
- **AI 助手集成**：[MCP 服务](mcp.md) · [客户端配置示例](mcp.md#配置客户端) · [工具列表](mcp.md#工具列表)
- **本地 HTTP 接口**：[internal/ui/API.md](../../internal/ui/API.md)（面向前端或外部集成）

## 维护、调优与故障排查

- **下载与更新**：[更新 ModAVD](maintenance.md#更新-modavd) · [补全 Google 组件](maintenance.md#补全-google-组件) · [磁盘用量、回收和整理](cli.md#磁盘管理)
- **日志与诊断**：[诊断模式](manager.md#诊断模式) · [检查和诊断命令](cli.md#检查与诊断) · [进程和日志](advanced.md#进程和日志)
- **高级配置与调优**：[ADB 和端口](advanced.md#adb-和端口) · [宿主调度和游戏优化](advanced.md#宿主调度和游戏优化) · [`modavd.toml` 配置参考](advanced.md#modavdtoml) · [环境变量一览](advanced.md#环境变量一览)

## 参与开发

- [代码结构](development.md#代码结构) · [构建](development.md#构建) · [测试](development.md#测试) · [国际化](development.md#国际化) · [贡献规范](development.md#贡献规范)
- 专题技术契约：[磁盘整理契约](../../internal/emu/COMPACT.md) · [磁盘回收契约](../protocols/TRIM.md) · [macOS 更新包协议](../../internal/update/MACOS.md) · [翻译规范](../../internal/i18n/README.md)
- [管理器组件发版](../component-release.md)
