# 客体宿主输入法

负责检查并按需安装随包宿主输入法 APK，在首次启用时执行一次性默认键盘选择（不覆盖用户后续手动切换）。

## 入口与文件

- [ime.go](ime.go)：`Run` 探测客体输入法现状、按版本与哈希决定是否安装并设为默认输入法。
- [setup.go](setup.go)：定义宿主输入法通道标识、新引擎最低版本要求及 APK 哈希计算。

## 边界

- 不读取用户输入，不持有启动锁；兼容性检查与进度上报由根包 [afterboot.go](../afterboot.go)、[afterboot_next.go](../afterboot_next.go) 和 [facades.go](../facades.go) 绑定。

## 验证

```bash
go test ./internal/emu/guestime
```

跨平台可直接运行，使用假设备连接。
