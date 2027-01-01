# 引擎依赖检查

**简体中文** | [English](README.en.md)

在仓库根目录执行。第一条命令运行隔离反例和目录检查，第二条同时采集三个目标的生产依赖，需在原生 Apple Silicon Mac 上运行。

```sh
go test -count=1 ./scripts/archcheck
CGO_ENABLED=1 go test -count=1 -v -tags=archcheck ./scripts/archcheck
```

用 `-args -targets=darwin` 单独运行 Mac 检查，或用 `-args -targets=linux,windows` 只采集两个 amd64 交叉目标。测试程序始终在本机执行。后两张图不包含 cgo，也不能证明已在 Windows 或 Linux 上实跑。没有 `archcheck` 构建标签时，普通测试不会采集生产图。标签只控制检查入口，生产图的附加构建标签取自 `GOFLAGS`。

默认还会用 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0` 导出包含测试包的依赖，检查测试是否引用了被构建标签排除的实现。用 `-args -targets=darwin-nocgo` 可单独执行。此项只编译，不运行交叉生成的程序。

## 通过条件

- `TestEmuLayout` 比对所有平台的 [emu 根包文件索引](../../internal/emu/ROOT_FILES.md)和实际 Go 文件，包括测试。每个直属 Go 子包的 README 也应列入[功能包索引](../../internal/emu/README.md)。可单独运行 `go test ./scripts/archcheck -run TestEmuLayout`。
- Darwin 检查核对 `uname -m`、Go 宿主与目标、cgo、工具链和 SDK。交叉设置 GOOS 不算原生验证。交叉构建逐项核对 GOOS、GOARCH 和 CGO_ENABLED。检查 `macos`、`posix/generation`、`posix`、`adb` 的原始文件归属，包括必须进入 `CgoFiles` 的 `proc_darwin.go` 和进入 `GoFiles` 的 `identity_posix.go`。
- 逐个解析 `go list -deps -export -json ./...` 的对象。只从这次构建取导出文件。导入缺边、包不完整或生产源码缺少导出文件均失败，内建的 unsafe 除外。生产图只走 `Imports`，测试导入单独统计。检查生产入口依赖闭包和 `go.mod` 中的 gRPC、protobuf。外部传递依赖的报告会定位引入它的本地 import，并显示完整路径。
- 从 CLI、UI、MCP 到引擎操作须经过 `emu`。检查直接和间接反向依赖。针对同时导出数据和操作的包，用目标平台导出信息解析具体符号和方法。只解析主模块的原始 `GoFiles` 和 `CgoFiles`。宿主判断和预览环境读取包含别名、点导入、包级初始化与函数值。动态环境键或传递读取函数需要逐处核对。
- [例外表](testdata/exceptions.tsv)的每节注明迁出阶段和原因。`adapter` 标记保留的系统入口。每行按文件、声明、符号匹配，后三列分别是 Darwin、Linux、Windows 的确切次数。新增、转移和减少都要核对，删掉已迁出的记录。不要用整包豁免或自动重建清单消除失败。

检查不修改仓库、不启动模拟器。还需单独执行原生 vet、测试和受影响包的竞态检测。托管 Mac 作业的覆盖状态单独记录。

Ubuntu 在 PR 和合并队列中检查 Linux、Windows 两张生产图，并对 Darwin 无 cgo 构建执行交叉 vet 和含测试包的编译检查。macos-15 只检查原生 Darwin cgo 图，合并队列跳过此作业。纯文档变更跳过此作业；代码改动只有 `_windows.go`、`_linux.go`（含对应测试）或 `scripts/test_*.py`、`scripts/test_*.mjs`、`tests/guards/test_*.py`（仅限该目录下的文件，不含子目录）、`tests/verify/test_verify_compact_process.py` 的 PR 也跳过（见 `scripts/ci_scope.py`）。

```sh
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet ./...
```
