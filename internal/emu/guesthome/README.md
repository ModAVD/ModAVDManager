# 客体桌面（HOME）

负责在 Android 实例中安装、校验和迁移轻量 HOME 桌面，同时尊重用户已自行选择的第三方桌面。

## 入口与文件

- [launcher.go](launcher.go)：`Install` 负责首次初始化安装；`EnsureClassic` 与 `EnsureNext` 负责后续冷启动检查、版本读回和迁移记录。

## 边界

- 复用启动流程绑定的同实例连接；何时允许执行以及何时记为初始化完成，由 [boot](../boot/) 的首次初始化流程与根包 [afterboot.go](../afterboot.go) 决定。

## 验证

```bash
go test ./internal/emu/guesthome
```

跨平台可直接运行，使用假设备连接。
