# 实例磁盘维护

负责实例镜像工具封装、数据盘扩容与自动增长、空间回收/整理策略，以及原子刷盘文件复制。

## 入口与文件

- [disk.go](disk.go) / [diskops.go](diskops.go)：封装 `qemu-img` 等镜像维护操作与磁盘信息读取。
- [launch_backing.go](launch_backing.go) 核验 Next 密钥盘及后备路径。[key_overlay.go](key_overlay.go) 验证镜像并处理迁移。上层在启动或创建锁内提供本轮实例与引擎规格。整包搬家和磁盘详情都通过管理器的 `SharedBacking` 回调核对共享数据盘，只接受已验证对象的规范相对路径和 qcow2 格式。独立盘仍要求本地 raw 后备。
- [datagrow.go](datagrow.go) / [datagrow_guest.go](datagrow_guest.go) / [datagrow_next.go](datagrow_next.go)：数据盘手动扩容与客体文件系统扩展（含 Next 引擎路径）。
- [autogrow.go](autogrow.go)：数据盘空间不足检测与自动扩容策略。
- [autotrim.go](autotrim.go) / [compact_policy.go](compact_policy.go) 定义自动 Trim 策略与离线磁盘整理（Compact）条件。[disk.go](disk.go) 在持锁后通过 `SharedBacking` 核对数据盘。整理和自动扩容遇到共享引用或未完成的换盘记录会停止。
- [dldisk.go](dldisk.go)：临时下载盘的挂载、探测与释放命令。
- [filecopy.go](filecopy.go) / [recovery_record.go](recovery_record.go)：独占新建并刷盘的文件复制、覆盖层变更前的恢复记录和整理副本的保留标记。
- [disk_links_windows.go](disk_links_windows.go) / [disk_links_darwin.go](disk_links_darwin.go) / [disk_links_other.go](disk_links_other.go)：按平台检查镜像链接。

## 边界

- 整台实例的克隆计划由 [clonetree](../clonetree/) 负责；实例锁与上层操作入口由根包 [facades.go](../facades.go) 绑定。

## 验证

```bash
go test ./internal/emu/disk
```

跨平台可直接运行；涉及真实磁盘整理和锁的 Windows 集成测试留在根包 [disk_windows_test.go](../disk_windows_test.go)。
