---
name: check-manager-change
description: 在 ModAVDManager 提交前按改动范围选择检查，定位页面回归测试，核对翻译并整理 PR 验证记录。
---

# 管理器提交前检查

**简体中文** | [English](SKILL.en.md)

提交前用这份指南查找测试并整理验证结果。改完代码、配置或构建流程后，按[文档同步流程](../sync-manager-docs/SKILL.md)核对中英文文档。

从管理器仓库根目录运行命令。先用 `git status --short` 核对工作区，再用 `git diff --name-status <基线>...HEAD` 查看分支已提交的改动。基线选这次 PR 的目标分支。按[仓库测试要求](../../../AGENTS.md#测试)跑适用的检查，下面几步帮助定位需要额外验证的行为。

## 从改动找到测试

- **页面脚本**。例如改了新建实例的卡片，运行 `git grep -n -F draft-card.js -- 'scripts/test_*.mjs'`。看命中处怎么加载模块。`test_create_ui.mjs` 直接导入卡片，`test_topbar_ui.mjs` 用的是替身。要验证卡片交互，运行 `node --experimental-vm-modules --test scripts/test_create_ui.mjs`。
- **界面或命令行文案**。运行 `go test ./internal/i18n -run '^TestCatalog$' -count=1`。按[翻译说明](../../../docs/i18n.md)处理缺失或过期的键，核对参数和页面的 `t()`，再跑一次。仅检查时不要带会改写词表的 `-update`。
- **Go 代码的依赖**。改了 Go 代码就运行 `go test -count=1 -tags=archcheck ./scripts/archcheck -args "-targets=linux,windows,darwin-nocgo"`，普通的 `go test ./...` 不包含它。没过时按[引擎依赖检查](../../../scripts/archcheck/README.md)处理。
- **跨平台 Go 代码**。在单独的子进程里设置交叉检查用的 `GOOS` 和 `GOARCH`，避免污染后续本机测试。记录每个目标平台的 `go vet` 结果，另列在本机实际执行的测试。

## 整理验证结果

用 `python -B -I -X utf8 scripts/privacy.py . --allowlist scripts/privacy-allowlist.json` 扫描仓库。提交前用 `git diff --cached --check` 检查已暂存的改动。

按 [PR 模板](../../../.github/pull_request_template.md)列出运行环境、命令、结果和未验证项。页面测试用替身模拟的请求要和真实实例上的操作分开写。关联主仓库的 issue 时单独写一行 `Refs ModAVD/ModAVD#<编号>`。
