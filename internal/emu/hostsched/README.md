# 宿主 CPU 调度计划

负责根据宿主 CPU 拓扑和其他运行中的模拟器负载，计算绑核/亲和性计划并在开机后应用和回读验证。

## 入口与文件

- [plan.go](plan.go)：根据宿主拓扑与负载计算 CPU 调度计划、亲和性掩码与提示信息。
- [apply.go](apply.go)：`Apply` 在跨根目录绑核锁内读取负载并应用计划；`OtherProcesses` 读取其他实例进程但不修改它们；`Readback` 回读本实例实际设置。
- [boot.go](boot.go)：核对启动器与子进程的关系，为选定启动轮次执行调度应用、Windows 回读和诊断日志记录。Windows 新引擎首次确认本轮启动器的 QEMU 子进程时就设置高于正常的优先级。接管运行中实例时跳过这步。开机后仍按原流程应用完整调度计划并回读。
- [ccd.go](ccd.go) 和 [ccd_watch.go](ccd_watch.go) 处理 Next 的显式单 CCD 策略。两个平台共用实例守护锁、容量检查、按负载选组、回读和恢复逻辑。仅在进程归属明确、完整的虚拟核线程集合与运行时 `-smp` 相符时才写亲和性。
- [Windows 接口](ccd_windows.go) 按 WHPX 线程名称和编号识别虚拟核，沿用原进程调度作为默认值。[Linux 接口](ccd_linux.go) 从 sysfs 读取共享 L3 和同核线程，核对 KVM 虚拟核描述符及各线程的客体时间，默认交给系统调度。两边的显式策略都不会修改整个进程的亲和性。

## 边界

- 计算逻辑不枚举或终止进程；其他进程仅用于估算负载，不接管也不修改。
- 客体内的忙等预算归 [guesttune](../guesttune/)；调用时机由根包 [afterboot.go](../afterboot.go)、[afterboot_next.go](../afterboot_next.go) 和 [facades.go](../facades.go) 绑定。
- 两种引擎共用。新引擎调的是它的 `qemu-system` 进程，不是启动程序；它不起客体忙等循环，不用计划里的余量。

## 验证

```bash
go test ./internal/emu/hostsched
```

跨平台可直接运行。
