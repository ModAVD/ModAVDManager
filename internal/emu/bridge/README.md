# 执行桥载荷、备份与跨重启事务

负责经典执行桥的完整底层规则：发布包文件清单与版本识别、跨重启进度与重启锁、更新恢复记录、离线覆盖层备份/回滚、后备镜像校验与 `rebase`，以及每游戏名单属性切换。

## 入口与文件

- [payload.go](payload.go)：`PayloadFiles` / `HostHashes` / `GuestID` / `PayloadID` / `IsDigest` 定义发布包与客体文件清单并计算统一版本标识。
- [task.go](task.go)：`Task` / `BootStore` 将多轮开关机映射为连续进度条，并从首次重启起持有独立重启锁。
- [journal.go](journal.go) / [confirm.go](confirm.go)：`Snapshot` 读写恢复记录与判定可重试故障；`Confirm` / `ConfirmRestored` 核对新开机载荷后提交结果并清备份。
- [backup.go](backup.go)：`CaptureBackup` / `RestoreBackup` / `DiscardBackup` 在关机状态下备份、校验与按序写回系统覆盖层。
- [backing.go](backing.go) / [backing_service.go](backing_service.go)：`BackingService` 登记与校验覆盖层后备镜像 SHA-256，并在路径失效时安全 `rebase`。
- [games.go](games.go) / [games_service.go](games_service.go)：`GamesService` 解析并设置执行桥游戏名单 `modavd.gate.*` 属性（支持两步切换与回读确认）。

## 边界

- 不获取实例级业务锁，不自行发起模拟器开关机或运行安装脚本；具体事务锁、跨重启调用顺序由根包 [bridge.go](../bridge.go)、[bridge_recovery.go](../bridge_recovery.go)、[bridge_update.go](../bridge_update.go)、[bridgeboot.go](../bridgeboot.go) 和 [facades.go](../facades.go) 绑定。
- Next 引擎的服务与执行桥列表规则在 [nextbridge](../nextbridge/)。

## 验证

```bash
go test ./internal/emu/bridge
```

包含 Windows 专属测试（`*_windows_test.go`），文件锁与离线写回的完整验证需在 Windows 运行。
