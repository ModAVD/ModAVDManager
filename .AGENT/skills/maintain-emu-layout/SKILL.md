---
name: maintain-emu-layout
description: 在 ModAVDManager 新增、移动或审查 internal/emu 的 Go 代码和测试时，判断功能包与 Manager 的职责，防止根目录重新平铺，并核对依赖和文件索引。
---

# 维护模拟器管理模块的目录

**简体中文** | [English](SKILL.en.md)

从[功能包索引](../../../internal/emu/README.md)找负责这项行为的包，再看它的 README 和[根包文件索引](../../../internal/emu/ROOT_FILES.md)。沿着调用方找到谁作决定、谁持锁、谁执行操作。

## 选择落点

- 能用已选实例、进程、路径或少量回调单独验证的规则，优先放入已有功能包，测试也放在同一个包里。例如开机等待与租约在 `boot`，关机顺序在 `shutdown`，宿主参数在 `hostlaunch`，后备镜像检查在 `disk`，游戏会话在 `game`。Classic、Next 或平台差异留在对应功能内。
- 根包保留对外入口、实例选择、跨包事务、进程和本轮开机身份的绑定。优先扩展相应入口。仅有一个新开关、平台或回归用例时，先找能承载它的现有实现和测试。只有现有包没有合适职责且可独立验证时，才考虑新功能包。
- 功能包不能反向导入 `emu`。传递已选的目标，保持锁顺序、取消、回滚和重启边界。多个包确实共用的协议才进 `contract`。避免为移动测试导出私有细节，也别把业务规则堆进 `facades.go`。
- CLI、UI 和 MCP 通过 `emu` 调用引擎。迁移返回类型时检查调用方实际使用的方法。类型别名可能让 `status.Text()` 直接落到子包，需要时由根包定义类型和公开方法。保持 JSON、错误码和调用方式兼容。

## 迁移与核验

1. 将独立测试移到实现所在包。用到真实 Manager、跨服务锁或平台后端的测试按职责和构建条件归组。核对文件名后缀、`//go:build`、`go:embed`、工作目录与测试夹具。别为减少文件数把无关用例拼进大文件。
2. 增删或重命名根包 Go 文件时，同步更新 [ROOT_FILES.md](../../../internal/emu/ROOT_FILES.md)。逐一链接现有文件，说明各自的职责，删除失效链接。功能包有变化时更新相应 README，新包在[模块索引](../../../internal/emu/README.md)链接到其 README。搜索旧路径，检查脚本和[架构例外表](../../../scripts/archcheck/testdata/exceptions.tsv)中的引用。
3. 在仓库根运行受影响包的测试和下列检查。首条检查目录与索引，无法判断职责是否合理。第二条检查生产依赖和跨平台编译，能发现类型别名造成的越层调用。先修正依赖，现有例外随代码迁移时逐项核对声明和各平台次数。原生 Mac 检查见[架构检查说明](../../../scripts/archcheck/README.md)。

```sh
go test -count=1 ./scripts/archcheck -run '^TestEmuLayout$'
go test -count=1 -tags=archcheck ./scripts/archcheck -args -targets=linux,windows,darwin-nocgo
```

按 [AGENTS.md](../../../AGENTS.md) 完成全仓检查和文档同步。说明保留在根包的原因，区分原生实测与交叉检查。
