# 实例设置

`Load` 读取 modavd.toml 并和环境变量合并；`BootSettings` 是 Manager 开机使用的入口，会补模板、补缺省说明，并记录没有生效的配置和固定值。每次开机只读一份快照。Windows 和 Linux 新引擎的单 CCD 调度另由[开机守护](../emu/hostsched/README.md)跟踪 `host.ccd_affinity` 的运行时变更。

管理器替用户改开关用 `Save`：只改指定的开关，其余内容原样保留，写不成时原文件不变。改字段和值的解析看 instsettings.go；开机时的补全、诊断或日志看 boot.go。运行 `go test ./internal/instsettings`，无需启动模拟器。真正的进程参数仍由启动包组装。
