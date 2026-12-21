# 语言、区域和时区

负责实例语言与时区选项校验、元数据持久化，以及在开机后向客体应用时区设置。

## 入口与文件

- [regional.go](regional.go)：`Choices` 校验请求参数，`Save` 持久化设置，`ApplyZoneOnce` 向客体应用时区。

## 边界

- 不修改宿主系统语言，不负责整机启动；调用入口由根包 [instance_update.go](../instance_update.go) 和 [facades.go](../facades.go) 绑定。

## 验证

```bash
go test ./internal/emu/regional
```

跨平台可直接运行。
