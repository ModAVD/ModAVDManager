# 应用网络代理

负责管理实例内按应用生效的代理配置、连通性探测以及向客体应用代理规则。

## 入口与文件

- [appproxy.go](appproxy.go)：`Service.Get` / `Set` / `Test` / `Apply` 负责读写配置、探测代理可达性与下发客体规则。

## 边界

- 不负责宿主端口分配或启动模拟器；实例运行状态检查与入口由根包 [facades.go](../facades.go) 绑定。

## 验证

```bash
go test ./internal/emu/appproxy
```

跨平台可直接运行。
