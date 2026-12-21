# macOS 与 Linux 共用的 ART 缓存和数据盘派生

**简体中文** | [English](README.en.md)

Apple Silicon Mac（启用 cgo）和 Linux x86_64 共用缓存、租约、回收和稀疏盘复制逻辑。本包把一次性 Android 环境导出的系统编译文件放进新的 ext4 数据盘，缓存只读基线，再为每个实例派生独立的可写文件。当前没有接入管理器的实例创建流程，现有实例、首次启动和克隆行为保持原样。

内置 Android 文件筛选仍只支持 API 35、ARM64、初始化版本 1。Linux 宿主测试沿用这组模拟输入。Next 的 x86_64 镜像还需单独确定和验证客体文件范围。

## 调用约定

1. 调用方提供受信任的私有工作目录、已验签的核心、每个工作区独立的 32 字节密钥和 `Donor` 回调。密钥应保存在缓存目录之外。仅使用适合此流程的未加密系统镜像，不能为启用基线而改变加密设置。
2. [Android](android.go) 要求核心内同时有 `libexec/modavd/mke2fs` 和 `libexec/modavd/e2fsck`。缺少工具、密钥无效或回调为空时返回 `nil`。调用方负责验证工具的来源和签名，以及是否改走常规初始化。
3. [Open](cache.go) 在工作目录下创建 `.bases/`。`Acquire` 按 API、ABI、核心清单和系统归档的摘要、初始化版本、数据盘容量查找基线。首次使用时构建，命中缓存时仍会重新计算磁盘摘要并调用 `Guest.Audit`。
4. 在新实例的私有目录上调用 [Lease.Derive](cache.go)，传入需要预留的字节数。派生结束后调用 `Lease.Close`。[Collect](gc.go) 优先回收过期的初始化版本，再按最近使用时间保留指定份数，跳过忙碌、未知和检查期间变更的条目。

## 隔离与磁盘

- `Donor` 必须在一次性环境内完成首次引导、ART 编译和导出，确认该环境已停机后才能报告成功。包内不启动模拟器，也不读取现有用户实例。调用方须确保源镜像可信。
- Android 适配器仅支持 API 35、arm64-v8a、初始化版本 1。它从 tar 流中提取系统目录下 Settings 应用的成对 dex 和 vdex 文件，核对 ELF 架构和 VDEX 标记，限制导出总量为 256 MiB、单文件为 96 MiB。它重建文件名和属性，在全新稀疏磁盘上格式化 ext4、清空文件系统 UUID 并执行只读检查。
- HMAC-SHA256 绑定基线键和停机后的磁盘摘要。审核时还会检查 ext4 超级块。隔离结论依赖可信回调、工具和受保护的密钥，单独一份 JSON 收据无法证明磁盘符合要求。
- 缓存目录内的每份基线只含只读磁盘和收据。构建和回收取排他锁，复用取共享锁。首次构建者持有排他锁直到租约关闭。
- 同一 APFS 卷上优先使用 `fclonefileat`。跨卷、非 APFS 或克隆返回 `EXDEV`、`ENOTSUP` 时才允许普通复制，复制前检查目标卷能容纳完整逻辑长度和预留空间。发布前再次校验内容摘要，拒绝覆盖已有的 `userdata-qemu.img`。
- [macOS](../../macos/baseline_darwin.go) 从两个打开的文件描述符检查卷，负责 APFS 克隆和排他重命名。[Linux](../../linux/move_linux.go) 使用稀疏复制与 `renameat2(RENAME_NOREPLACE)`。文件系统缺少原子防覆盖能力时交付失败，保留已有目标。

## 测试

```sh
go test -race -count=1 ./internal/posix/baseline
```

默认测试使用合成磁盘和模拟的编译文件，覆盖稀疏复制、并发、回收、隔离和拒绝覆盖。APFS 上另测真实克隆。设置 `MODAVD_TEST_E2FSPROGS` 指向包含 `misc/mke2fs`、`e2fsck/e2fsck` 和 `debugfs/debugfs` 的可信临时构建目录，可额外运行 `TestAndroidExt4`，验证格式化和文件读回。这些测试不启动真实 Android，也不测量首次启动耗时。
