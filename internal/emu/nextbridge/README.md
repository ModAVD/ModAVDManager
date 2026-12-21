# Next 引擎服务与执行桥列表

负责 Next 引擎的每实例服务配置与载荷、本轮服务启动回执、执行桥游戏/直接链接列表的编解码与校验，以及执行桥状态控制规则。

## 入口与文件

- [service.go](service.go) / [services.go](services.go)：服务配置、载荷准备、`Expect.Verify` 以及服务启动脚本生成。
- [boot_record.go](boot_record.go)：读写本轮服务回执并核对进程身份。
- [lists.go](lists.go)：执行桥列表的编码、客体探针与回读校验。
- [control.go](control.go)：Next 执行桥身份标识、支持判定、设置校验、失败回退脚本及 QEMU 核对错误构造。

## 边界

- 只接收根目录、日志和少量持久化回调；何时写回执、切列表和带参启动由根包 [start.go](../start.go)、[bridge_next_control.go](../bridge_next_control.go) 和 [facades.go](../facades.go) 绑定。

## 验证

```bash
go test ./internal/emu/nextbridge
```

纯规则测试跨平台可直接运行；Manager 级集成测试留在根包 [bridge_next_windows_test.go](../bridge_next_windows_test.go) 和 [next_logic_test.go](../next_logic_test.go)。
