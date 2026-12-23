# 客体桌面（HOME）

负责在 Android 实例中安装、校验和迁移轻量 HOME 桌面，同时尊重用户已自行选择的第三方桌面。

## 入口与文件

- [launcher.go](launcher.go)：`Install` 负责首次初始化安装；`EnsureClassic` 与 `EnsureNext` 负责后续冷启动检查、版本读回和迁移记录。
- [FlushRestrictions.java](flush/FlushRestrictions.java) 在新引擎首次初始化卸载原生桌面后，请求系统立即保存用户 0 的应用状态。仍以卸载返回后观察到的文件修改时间变化为准。接口不可用时继续等系统定时写盘。

## 边界

- 复用启动流程绑定的同实例连接；何时允许执行以及何时记为初始化完成，由 [boot](../boot/) 的首次初始化流程与根包 [afterboot.go](../afterboot.go) 决定。

## 验证

```bash
go test ./internal/emu/guesthome
```

跨平台可直接运行，使用假设备连接。

普通构建直接使用仓库里的 DEX。修改 Java 后，用 JDK 和固定版本的 D8 运行 `python internal/emu/guesthome/flush/generate.py --r8 <r8-8.3.37.jar>`，加 `--check` 可核对生成结果。下载地址和 SHA-256 见脚本。
