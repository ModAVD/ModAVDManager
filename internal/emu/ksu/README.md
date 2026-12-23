# KernelSU 启用与模块

负责经典引擎的 KernelSU 安装、卸载、ramdisk 证明与回退，以及 Next 引擎的 KernelSU 模块构建、库/桥接载荷准备与启动前部署。

## 入口与文件

- [service.go](service.go) / [helpers.go](helpers.go)：`Service` 依赖注入定义与通用辅助函数。
- [kernelsu.go](kernelsu.go) / [kernelsu_proof.go](kernelsu_proof.go)：经典引擎 KernelSU 的启用、清除及 ramdisk 证明校验。
- [kernelsu_next.go](kernelsu_next.go) / [kernelsu_next_bridge.go](kernelsu_next_bridge.go) / [kernelsu_next_libs.go](kernelsu_next_libs.go) / [kernelsu_next_bridge.sh](kernelsu_next_bridge.sh) / [minitouch.go](minitouch.go) / [wifi.go](wifi.go)：Next 引擎模块构建、执行桥脚本、主屏触控 SELinux 策略、用第二块网卡建 Wi-Fi 与原生库载荷管理。
- [digitalis.go](digitalis.go) / [digitalis_guest.go](digitalis_guest.go)：Digitalis 组件校验，Linux 的可选模块。[digitalis_play.go](digitalis_play.go) / [digitalis_play_postfs.sh](digitalis_play_postfs.sh)：Windows 的模块、挂载和开机后探测；选哪个转译层、退回和记录在根包 [translator.go](../translator.go)。
- [stock_linker.go](stock_linker.go) 为 Linux Next 单独打包和校验 linker64 符号别名模块，按本次启动参数决定是否挂载，并在 zygote64 的挂载命名空间里核对哈希。

## 边界

- 通过回调接收根目录、日志、ADB、启停与锁能力，不导入 `modavd/internal/emu`；何时持桥锁、重启和恢复由根包 [start.go](../start.go)、[afterboot_next.go](../afterboot_next.go) 与 [facades.go](../facades.go) 绑定。

## 验证

包内测试（如 [minitouch_test.go](minitouch_test.go)、[stock_profile_test.go](stock_profile_test.go)）与根包接线/回归测试可一起运行：

```bash
go test ./internal/emu/ksu ./internal/emu
```

含 Windows 专属测试，完整验证需在 Windows 运行。
