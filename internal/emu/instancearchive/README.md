# 已关机 Next 实例的归档

`instancearchive` 负责单个实例的磁盘归档，不备份模拟器安装目录。Manager 入口在 [instance_archive.go](../instance_archive.go)，负责引擎与关机状态检查、实例编号、锁和注册；本包不启动模拟器。

- `Codec.Write` 将清单、基础数据盘已写入的区段和两层磁盘的差异写入 `.modavd`。显式写零的区段和没有覆盖的区段不同。已有归档不会被替换。
- `Codec.Open` 校验清单、格式版本和各段边界。`Codec.Restore` 用本机匹配的系统镜像重建磁盘，逐盘比较可见数据。归档成员的名字不会作为本机路径使用。
- `Install` 先在新目录完成重建，再发布、注册新实例。发布之前失败不向用户登记半成品。

从仓库根目录运行 `go test -v ./internal/emu/instancearchive`。真实磁盘格式的往返测试使用相邻的 `qemu-img` 和 `qemu-io`；可用 `MODAVD_TEST_QEMU_IMG` 指向前者。测试创建自己的稀疏磁盘和后备文件，不需要现有实例或 Android 开机。
