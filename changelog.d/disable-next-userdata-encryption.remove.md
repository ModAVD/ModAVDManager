新引擎启动时尝试关闭客体 userdata 的 `qemu.encrypt` 开关；`encryptionkey.img` 仍保留，已有加密数据盘不会自动迁移为明文。

The new engine now attempts to disable the guest userdata `qemu.encrypt` switch; `encryptionkey.img` remains in place and existing encrypted data disks are not migrated automatically.
