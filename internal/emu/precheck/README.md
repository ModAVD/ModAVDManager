# 宿主与组件预检查

负责在创建或启动实例前检查宿主环境、磁盘空间、虚拟化加速、Vulkan 能力以及必需组件是否齐全可用。

## 入口与文件

- [check.go](check.go) / [types.go](types.go)：`Checker` 汇总系统、磁盘和组件检查结果；`types.go` 定义检查项结构。
- Windows 新引擎启动时，路径、组件和模拟器检查通过后，并行探测硬件虚拟化和 Vulkan。仍按原顺序报告阻断项，Vulkan 只作提醒。取消或检查失败时，等待探测进程退出后再返回。
- [check_darwin.go](check_darwin.go) / [check_other.go](check_other.go)：按平台实现宿主检查逻辑。
- [vkprobe.go](vkprobe.go) / [vkprobe_windows.go](vkprobe_windows.go) / [vkprobe_other.go](vkprobe_other.go)：宿主 Vulkan 能力探测。

## 边界

- 只做只读检测并报告问题，不修改配置，也不发起实例启动。

## 验证

```bash
go test ./internal/emu/precheck
```

跨平台可直接运行。
