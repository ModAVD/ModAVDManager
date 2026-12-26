# 按实例选引擎：设计稿（B1）

[阅读完整设计稿](../../docs/architecture/ENGINE-DESIGN.md#按实例选引擎设计稿b1)。以下保留原章节入口。

## 0. 摘要

[查看摘要](../../docs/architecture/ENGINE-DESIGN.md#0-摘要)

### 下一版：新引擎执行桥

[阅读本节](../../docs/architecture/ENGINE-DESIGN.md#下一版新引擎执行桥)

## 1. 现状：宿主表里混进了引擎

[阅读第 1 节](../../docs/architecture/ENGINE-DESIGN.md#1-现状宿主表里混进了引擎)

## 2. 引擎描述

[阅读第 2 节](../../docs/architecture/ENGINE-DESIGN.md#2-引擎描述)

### 2.1 元数据

[阅读第 2.1 节](../../docs/architecture/ENGINE-DESIGN.md#21-元数据)

### 2.2 `engine.Spec` 草稿

[阅读第 2.2 节](../../docs/architecture/ENGINE-DESIGN.md#22-enginespec-草稿)

### 2.3 `emu.engineOps` 草稿

[阅读第 2.3 节](../../docs/architecture/ENGINE-DESIGN.md#23-emuengineops-草稿)

### 2.4 两种引擎对照

[阅读第 2.4 节](../../docs/architecture/ENGINE-DESIGN.md#24-两种引擎对照)

### 2.5 `Platform` 里留什么

[阅读第 2.5 节](../../docs/architecture/ENGINE-DESIGN.md#25-platform-里留什么)

### 2.6 目录和文件名

[阅读第 2.6 节](../../docs/architecture/ENGINE-DESIGN.md#26-目录和文件名)

### 2.7 新引擎的自编标记和版本（B3 新定，待维护者确认）

[阅读第 2.7 节](../../docs/architecture/ENGINE-DESIGN.md#27-新引擎的自编标记和版本b3-新定待维护者确认)

## 3. 调用点清单

[阅读第 3 节](../../docs/architecture/ENGINE-DESIGN.md#3-调用点清单)

### 3.1 `internal/root/`

[阅读第 3.1 节](../../docs/architecture/ENGINE-DESIGN.md#31-internalroot)

### 3.2 `internal/avd/`

[阅读第 3.2 节](../../docs/architecture/ENGINE-DESIGN.md#32-internalavd)

### 3.3 `internal/emu/`：启动和开机

[阅读第 3.3 节](../../docs/architecture/ENGINE-DESIGN.md#33-internalemu启动和开机)

### 3.3b `internal/emu/`：检查、开机后设置、首次开机

[阅读第 3.3b 节](../../docs/architecture/ENGINE-DESIGN.md#33b-internalemu检查开机后设置首次开机)

### 3.3c 新引擎首个版本做哪些开机后步骤（B5 已定）

[阅读第 3.3c 节](../../docs/architecture/ENGINE-DESIGN.md#33c-新引擎首个版本做哪些开机后步骤b5-已定)

### 3.4 `internal/emu/`：进程、状态、关机

[阅读第 3.4 节](../../docs/architecture/ENGINE-DESIGN.md#34-internalemu进程状态关机)

### 3.5 `internal/emu/`：窗口、遮罩、磁盘、克隆、新建、导入

[阅读第 3.5 节](../../docs/architecture/ENGINE-DESIGN.md#35-internalemu窗口遮罩磁盘克隆新建导入)

### 3.6 `internal/adb/` 与 `internal/win/`

[阅读第 3.6 节](../../docs/architecture/ENGINE-DESIGN.md#36-internaladb-与-internalwin)

### 3.7 `internal/update/`

[阅读第 3.7 节](../../docs/architecture/ENGINE-DESIGN.md#37-internalupdate)

### 3.8 `internal/report/`

[阅读第 3.8 节](../../docs/architecture/ENGINE-DESIGN.md#38-internalreport)

### 3.9 `internal/guestpatch/`

[阅读第 3.9 节](../../docs/architecture/ENGINE-DESIGN.md#39-internalguestpatch)

### 3.10 `internal/ui/web/js/`

[阅读第 3.10 节](../../docs/architecture/ENGINE-DESIGN.md#310-internaluiwebjs)

### 3.11 `internal/cli/`、MCP、UI 处理

[阅读第 3.11 节](../../docs/architecture/ENGINE-DESIGN.md#311-internalclimcpui-处理)

### 3.12 搜出来的其它地方

[阅读第 3.12 节](../../docs/architecture/ENGINE-DESIGN.md#312-搜出来的其它地方)

## 4. 按任务分组

[阅读第 4 节](../../docs/architecture/ENGINE-DESIGN.md#4-按任务分组)

### B2 引擎标记和建实例

[查看 B2 的设计](../../docs/architecture/ENGINE-DESIGN.md#b2-引擎标记和建实例)

### B3 组件和自编版判定

[查看 B3 的设计](../../docs/architecture/ENGINE-DESIGN.md#b3-组件和自编版判定)

### B4 启动参数和环境

[查看 B4 的设计](../../docs/architecture/ENGINE-DESIGN.md#b4-启动参数和环境)

### B5 进程认领、状态和关机

[查看 B5 的设计](../../docs/architecture/ENGINE-DESIGN.md#b5-进程认领状态和关机)

### B6 管理器起窗口程序

[查看 B6 的设计](../../docs/architecture/ENGINE-DESIGN.md#b6-管理器起窗口程序)

### B7 更新时判断在用

[查看 B7 的设计](../../docs/architecture/ENGINE-DESIGN.md#b7-更新时判断在用)

### B8 问题包

[查看 B8 的设计](../../docs/architecture/ENGINE-DESIGN.md#b8-问题包)

### B9 界面

[查看 B9 的设计](../../docs/architecture/ENGINE-DESIGN.md#b9-界面)

### B10 磁盘工具按类型

[查看 B10 的设计](../../docs/architecture/ENGINE-DESIGN.md#b10-磁盘工具按类型)

### B11 客体补丁按镜像选

[查看 B11 的设计](../../docs/architecture/ENGINE-DESIGN.md#b11-客体补丁按镜像选)

### B12 导入源加老实例

[查看 B12 的设计](../../docs/architecture/ENGINE-DESIGN.md#b12-导入源加老实例)

## 5. 单测怎么做

[阅读第 5 节](../../docs/architecture/ENGINE-DESIGN.md#5-单测怎么做)

### 5.1 经典逐字节不变

[阅读第 5.1 节](../../docs/architecture/ENGINE-DESIGN.md#51-经典逐字节不变)

### 5.2 假执行器和临时根

[阅读第 5.2 节](../../docs/architecture/ENGINE-DESIGN.md#52-假执行器和临时根)

### 5.3 引擎解析和描述表

[阅读第 5.3 节](../../docs/architecture/ENGINE-DESIGN.md#53-引擎解析和描述表)

### 5.4 进程认领

[阅读第 5.4 节](../../docs/architecture/ENGINE-DESIGN.md#54-进程认领)

### 5.5 不碰真实根和正在跑的模拟器

[阅读第 5.5 节](../../docs/architecture/ENGINE-DESIGN.md#55-不碰真实根和正在跑的模拟器)

## 6. PR 先后顺序

[阅读第 6 节](../../docs/architecture/ENGINE-DESIGN.md#6-pr-先后顺序)

## 7. 拿不准的地方

[阅读第 7 节](../../docs/architecture/ENGINE-DESIGN.md#7-拿不准的地方)

### 7.1 引擎字面量和显示名

[阅读第 7.1 节](../../docs/architecture/ENGINE-DESIGN.md#71-引擎字面量和显示名)

### 7.2 新引擎目录

[阅读第 7.2 节](../../docs/architecture/ENGINE-DESIGN.md#72-新引擎目录)

### 7.3 描述类型放哪、怎么拆

[阅读第 7.3 节](../../docs/architecture/ENGINE-DESIGN.md#73-描述类型放哪怎么拆)

### 7.4 新引擎的数据盘格式和创建者

[阅读第 7.4 节](../../docs/architecture/ENGINE-DESIGN.md#74-新引擎的数据盘格式和创建者)

### 7.5 新引擎的进程认领

[阅读第 7.5 节](../../docs/architecture/ENGINE-DESIGN.md#75-新引擎的进程认领)

### 7.6 新引擎的截图

[阅读第 7.6 节](../../docs/architecture/ENGINE-DESIGN.md#76-新引擎的截图)

### 7.7 窗口程序和它的窗口匹配

[阅读第 7.7 节](../../docs/architecture/ENGINE-DESIGN.md#77-窗口程序和它的窗口匹配)

#### 现有窗口功能在新引擎上的取舍（B6）

[阅读本节](../../docs/architecture/ENGINE-DESIGN.md#现有窗口功能在新引擎上的取舍b6)

#### E33 第一步：先发认得新布局的更新器（Windows）

[查看 E33 的第一步](../../docs/architecture/ENGINE-DESIGN.md#e33-第一步先发认得新布局的更新器windows)

### 7.8 预览开关

[阅读第 7.8 节](../../docs/architecture/ENGINE-DESIGN.md#78-预览开关)

### 7.9 内存选项

[阅读第 7.9 节](../../docs/architecture/ENGINE-DESIGN.md#79-内存选项)

### 7.10 磁盘工具的范围

[阅读第 7.10 节](../../docs/architecture/ENGINE-DESIGN.md#710-磁盘工具的范围)

### 7.11 `Platform` 字段是立即删还是留别名

[阅读第 7.11 节](../../docs/architecture/ENGINE-DESIGN.md#711-platform-字段是立即删还是留别名)

### 7.12 组件是每引擎一行还是合并

[阅读第 7.12 节](../../docs/architecture/ENGINE-DESIGN.md#712-组件是每引擎一行还是合并)

### 7.13 克隆跨类型

[阅读第 7.13 节](../../docs/architecture/ENGINE-DESIGN.md#713-克隆跨类型)

### 7.14 `trampoline.force_version` 什么时候写

[阅读第 7.14 节](../../docs/architecture/ENGINE-DESIGN.md#714-trampolineforce_version-什么时候写)

### 7.15 旧管理器打开新实例

[阅读第 7.15 节](../../docs/architecture/ENGINE-DESIGN.md#715-旧管理器打开新实例)

### 7.16 API 37 镜像由谁下载

[阅读第 7.16 节](../../docs/architecture/ENGINE-DESIGN.md#716-api-37-镜像由谁下载)

### 7.17 新类型什么时候初始化

[阅读第 7.17 节](../../docs/architecture/ENGINE-DESIGN.md#717-新类型什么时候初始化)

### 7.18 上机时看到的其他已知限制

[阅读第 7.18 节](../../docs/architecture/ENGINE-DESIGN.md#718-上机时看到的其他已知限制)

## 8. 风险

[阅读第 8 节](../../docs/architecture/ENGINE-DESIGN.md#8-风险)
