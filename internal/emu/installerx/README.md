# 系统安装器部署与恢复

负责随包 `InstallerX-Revived` 的载荷校验、已安装版本探测、部署脚本生成、`pending`/`parked` 状态标记，以及在线/离线恢复和还原原版系统安装器。

## 入口与文件

- [service.go](service.go) / [payload.go](payload.go)：`Service` 依赖回调定义与载荷/清单校验。
- [install.go](install.go)：部署流程与安装结果判定。
- [state.go](state.go)：`pending`/`parked` 状态标记读写与覆盖层归档。
- [recovery.go](recovery.go)：异常后的在线/离线恢复与原版还原流程。

## 边界

- 不导入 `modavd/internal/emu`；何时允许执行、是否先停实例以及重启顺序由根包 [bridge.go](../bridge.go)、[start.go](../start.go)、[afterboot.go](../afterboot.go) 和 [facades.go](../facades.go) 决定。

## 验证

```bash
go test ./internal/emu/installerx
```

纯规则测试跨平台可直接运行；Windows 集成测试留在根包 `internal/emu`。
