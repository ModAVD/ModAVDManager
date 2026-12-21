# macOS 与 Linux 的实验性 ART 缓存

**简体中文** | [English](README.en.md)

这份草稿用合成的 Settings 编译文件测试缓存、回收和磁盘派生。输出是独立的 raw ext4 数据盘。现有 Manager 使用 qcow2 覆盖层，本包尚未接入实例创建、首次启动或克隆，现有实例不会读取这份缓存。

## 调用约定

1. 调用方提供私有工作目录、已验签的核心、每个工作区独立的 32 字节密钥及 `Donor` 回调。密钥保存在缓存目录外。只选用适合这个流程的未加密镜像，保持镜像原有的加密设置。
2. [Android](android.go) 返回 `(Guest, error)`。配置无效、缺少工具、权限不足和路径指向链接分别报错。允许父目录别名，例如 macOS 上的 `/var`。核心本身和核心内的 `libexec/modavd/mke2fs`、`libexec/modavd/e2fsck` 必须位于核验后的实际路径。调用方负责核实工具来源及签名，决定缺少工具时是否改用常规初始化。
3. [Open](cache.go) 在工作目录下创建 `.bases/`。`Acquire` 按 API、ABI、核心清单、系统镜像摘要、初始化版本和容量查找基线。首次构建后由所有调用方重新取得共享锁。只有本次构建的文件身份、变更时间、大小和收据仍匹配时才复用这次校验。再次命中缓存时重新计算内容摘要并调用 `Guest.Audit`。
4. [Lease.Derive](cache.go) 接收新实例的私有目录及预留字节数。派生结束后调用 `Lease.Close`。[Collect](gc.go) 优先淘汰过时版本，再按最近使用时间保留指定数量。遇到错误继续检查其他项，最后汇总错误。

## 数据边界

- `Donor` 负责一次性环境的启动、编译、导出及停机确认。包内没有模拟器启动器，也不会检查真实设备上的账号、GSF 或 Android ID。可信来源和完整停机由调用方保证。
- 通用缓存允许不同 ABI。内置 Android 适配器仅接受 API 35、arm64-v8a、初始化版本 1 的 Settings 系统应用。只取成对的 dex 和 vdex，检查 ELF 架构、VDEX 标记、路径和长度。单文件上限 96 MiB，导出总量上限 256 MiB。允许常见 PAX 时间等元数据，重建文件属性，拒绝未知扩展和客体 xattr。当前没有生成或验证 Android 所需的 SELinux 标签，不能据此判断 Android 35 能否启动或复用这些文件。
- 格式化新的稀疏 ext4 文件后执行只读检查。工具超时、取消及本机 I/O 错误保留原错误类型。HMAC-SHA256 绑定缓存键和磁盘内容摘要，`Audit` 验证该绑定及超级块。收据本身无法证明客体已正确停机或完成全部初始化。
- 在同一个本地 APFS 卷上优先使用 [macOS 克隆](../../macos/baseline_darwin.go)。跨卷、缺少克隆支持或遇到 `EXDEV`、`ENOTSUP`、`EOPNOTSUPP` 时才走稀疏复制。按实际分配量估算空间，以 4 KiB 为单位跳过全零页，复制后重新检查预留空间。发布前核对目标摘要，已有目标立即拒绝。最终发布使用 [macOS](../../macos/move_darwin.go) 或 [Linux](../../linux/move_linux.go) 的原子防覆盖重命名。
- 如果发布后尚未设为只读就退出，后续请求须在独占锁内重新验证完整磁盘和收据才能封存。回收只处理能按键识别且未占用的暂存目录与空锁。保留未知目录、链接及可能仍有进程运行的临时客体目录。

## 测试

```sh
go test -race -count=1 ./internal/posix/baseline
```

默认用例使用合成磁盘，APFS 上另测真实克隆。[Linux 专项检查](../../../.github/workflows/baseline-ext4.yml) 编译固定版本的 e2fsprogs，设置 `MODAVD_TEST_E2FSPROGS` 并运行 `TestAndroidExt4`。也可手动将该变量指向含有 `misc/mke2fs`、`e2fsck/e2fsck` 和 `debugfs/debugfs` 的可信构建目录。用例会核对目录，用 `debugfs stat` 检查两份文件的权限为 `0644`、用户和组均为 `1000`，再读回文件逐字节比较。未设置变量时该用例跳过。

合入实例流程前，仍需核对 qcow2 磁盘契约、SELinux 标记和不同客体环境，在真实 Android 35 上验证启动、身份隔离和加载耗时。
