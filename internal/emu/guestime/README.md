# 客体宿主输入法

负责检查并按需安装随包宿主输入法 APK，在首次启用时执行一次性默认键盘选择（不覆盖用户后续手动切换）。

## 入口与文件

- [ime.go](ime.go)：`Run` 探测客体输入法现状、按版本与哈希决定是否安装并设为默认输入法。
- [session.go](session.go)、[sessions.go](sessions.go)：没有窗口的实例，打字期间保持一条到输入法的连接，发送文字和按键；打开窗口、关机、收起键盘或一段时间没打字时放开。发送前核对对端身份（[commit.go](commit.go)）。
- [setup.go](setup.go)：定义宿主输入法通道标识、新引擎最低版本要求及 APK 哈希计算。

## 边界

- 打的字不写日志、不进错误信息，不持有启动锁；兼容性检查与进度上报由根包 [afterboot.go](../afterboot.go)、[afterboot_next.go](../afterboot_next.go) 和 [facades.go](../facades.go) 绑定。

## 验证

```bash
go test ./internal/emu/guestime
```

跨平台可直接运行，使用假设备连接。
