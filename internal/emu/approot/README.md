# 应用 root 设置

负责管理客体应用的 root 授权配置、状态查询，以及与客体侧的授权同步边界。

## 入口与文件

- [app_root.go](app_root.go)：应用级 root 设置的校验、状态汇总与持久化。
- [app_root_guest.go](app_root_guest.go)：与客体侧交互读取和写入应用 root 授权的边界封装。

## 边界

- 不管理全局实例生命周期或 KernelSU 自身安装（KernelSU 在 [ksu](../ksu/)）。

## 验证

```bash
go test ./internal/emu/approot
```

跨平台可直接运行。
