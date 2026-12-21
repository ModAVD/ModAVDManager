# 客体库补丁与转译层开关

负责客体底层库补丁的协议与烘焙规则、API 37 `linker64` 符号名别名挂载，以及转译层直接链接（`ndk_direct_chain`）和每游戏准确 SIGSEGV 开关属性管理。

## 入口与文件

- [fix.go](fix.go) / [foreground.go](foreground.go) / [bake.go](bake.go)：`libfix.sh` 的镜像/补丁选择、状态解析、挂载命令、接管态前台阻断判定，以及覆盖层烘焙计划与直接链接开机脚本。
- [linker_service.go](linker_service.go) / [linker_mount.go](linker_mount.go) / [linker_record.go](linker_record.go)：`LinkerService` 为 API 37 x86_64 客体制作、缓存并挂载 `linker64` 符号名别名。
- [directchain.go](directchain.go)：`DirectChainService` 管理每游戏 ARM 转译层直接链接属性、探针解析与回读报告。
- [nosigsegv.go](nosigsegv.go)：`NoSigsegvService` 管理客体每包 `modavd.ndk.nosigsegv.*` 属性与回读报告。

## 边界

- `libfix.sh` 规则部分不直接访问 ADB，何时持锁、推脚本、重启 `zygote` 和等待框架恢复由根包 [guestfix.go](../guestfix.go) 与 [guestbake.go](../guestbake.go) 控制；其余服务通过回调接收客体连接，调用时机由 [afterboot.go](../afterboot.go) 与 [facades.go](../facades.go) 绑定。

## 验证

```bash
go test ./internal/emu/guestfix
```

跨平台可直接运行。
