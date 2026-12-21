# Play 商店状态与配置

负责检查客体 Google Play 商店的启用状态与前提条件，并执行配置意图脚本。

## 入口与文件

- [playstore.go](playstore.go)：`Service.Check` 与 `Service.Run` 负责状态检查、配置执行与结果解析。

## 边界

- 宿主进程管理与锁留在根包 `internal/emu`；语言/地区设置归 [regional](../regional/)。

## 验证

```bash
go test ./internal/emu/playstore
```

跨平台可直接运行。
