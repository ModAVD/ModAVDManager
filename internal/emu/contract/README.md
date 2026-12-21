# 模块间共享的数据格式

存放 `internal/emu` 多个子包共同依赖的轻量数据类型、协议常量和纯格式校验函数，避免子包之间产生循环依赖。

## 入口与文件

- [progress.go](progress.go)：开机/创建进度事件与 ETA 结构。
- [boot.go](boot.go) / [boot_id.go](boot_id.go)：启动身份、就绪状态与 `boot_id` UUID 格式校验（`IsBootID`）。
- [guesttext.go](guesttext.go) / [helpers.go](helpers.go)：客体命令输出的通用文本解析、跨包复用的轻量工具函数（`Tail`、`OutputLines`、`OrText`、`CtxErr`、`RegularFile`、`IsSHA256Hex`、`WriteFileReplace`、`PyList`、`ConsolePortOfSerial`）及统一常量 `StatusAdbTimeout`。
- [next_service.go](next_service.go) / [overlay.go](overlay.go) / [rootinfo.go](rootinfo.go)：Next 服务启动参数常量、可写覆盖层文件名清单、根目录信息结构。

## 边界

- 只放多个子包确实共用的纯数据结构与常量，不放带状态的服务实例或流程编排逻辑。

## 验证

```bash
go test ./internal/emu/contract
```

跨平台可直接运行。
