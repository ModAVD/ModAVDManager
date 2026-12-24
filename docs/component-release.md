# 管理器组件发版

[中文](component-release.md) | [English](component-release.en.md)

管理器号 **M** 表示 GUI 和 CLI 的版本，不是本机安装的 ModAVD 整包号 **B**。组件单独发版不会升级现有整包。`internal/buildinfo/buildinfo.go` 中的数字只供开发构建，不表示已发布。

## 发版与重试

1. 先合入代码并完成审查。正常入口是在组织 `main` 历史中的提交上新建规范的 `vX.Y.Z` tag。独立版本从 1.0.0 开始，0.x 保留历史包格式。每段为 0 至 65535，不加前导零。即使该 tag 当时发版失败，版本号也已占用，不要移动或删除。
2. 只读任务校验 tag、解引用后的提交、main 历史及版本数字顺序。双语说明从**上次已正式发布的管理器 Release**算起，不从最近占用的 tag 算起。还会核对 `scripts/macos-builder.sha` 是主仓 ModAVD 已合入 main 的精确提交。缺少这一固定提交时，即使关闭 macOS，也不能第一次独立发版。
3. Windows x64 必须成功。macOS arm64 和实验性 Linux x64 默认同时构建，只有各自验收过的 ZIP 才能上传。可选平台构建失败时在说明中注明；若已经声明通过却缺少附件或摘要不符，则整次不发。缺 Mac 附件不能拿 Windows 包或旧管理器补位。Mac 只带 ad-hoc 完整性签名，不带 Developer ID 签名或公证。
4. 可选平台长期排队时，**取消原运行并确认没有 Release**。然后**从 main** 手动重试 `release` 工作流，填写原有的 `tag`，仅按需将 `build_macos` 或 `build_linux` 改为 false。不要新建 tag 或改用 main 当前提交构建。已发布的附件不可变，不补传、不覆盖。
5. 只有最终任务有写权限。它只收本次 tag 运行中通过验收的 ZIP，重算按名排序、LF 换行的 `SHA256SUMS.txt`，针对已有 tag 发布，再核远端 tag 及实际附件的文件名、大小和摘要。仍须保护发布 tag 并审查工作流；管理员若能替换工作流代码，这不在工作流自身可防护的范围内。

## 不发布的复建与预演

使用 tag 指向的精确管理器提交、该提交 `go.mod` 指定的 Go、Python 3.11 以上和全新输出位置。克隆时保留原始 tag，任意分支的 HEAD 不能替代。下面只检出**已存在**的 tag，不推送。

Windows x64（PowerShell 7）：

```powershell
$tag = 'v1.0.0' # 示例，以实际已发布 tag 为准
git checkout --detach $tag
$rev = git rev-parse HEAD
$m = $tag.Substring(1)
./scripts/component-release.ps1 -Version $m -SourceSHA $rev -OutputZip "../ModAVDManager-$m-win-x64.zip"
```

两份独立工作树各用自己的 Go 缓存。每份先注入 M，再生成 Windows 资源。从两个 ZIP 分别运行 CLI 和 GUI 核版本、校验两份资源的文字与数字字段，再逐一比对两份 EXE 和 ZIP 的摘要。不提交变更后的资源。

Linux x86-64 使用 Ubuntu 24.04，安装工作流所列构建依赖和 Xvfb。无动态库的 CLI 测试需要免密码执行 `sudo chroot`：

```sh
tag=v1.0.0 # 示例
git checkout --detach "$tag"
rev=$(git rev-parse HEAD); m=${tag#v}
python3 -B -I scripts/build_component.py linux-x64 --version "$m" --revision "$rev" --output "../ModAVDManager-$m-linux-x64.zip"
```

Linux ZIP 只带 GTK 管理器、独立 CLI、许可证和[启动说明](../scripts/linux-component-readme.txt)，不带 SDK。验收会从 ZIP 解压后运行两个入口，并在 Xvfb 上检查原生窗口与浏览器交接。不会启动模拟器，也不据此声称通过真实用户桌面测试。

macOS Apple Silicon 需 Python 3.11 以上、Xcode 命令行工具及 tag 指定的 Go。在独立 ModAVD 克隆中检出 `scripts/macos-builder.sha` 所写的**精确**提交，在干净的管理器 tag 检出中执行：

```sh
tag=v1.0.0 # 示例
git checkout --detach "$tag"
rev=$(git rev-parse HEAD); m=${tag#v}
git -C ../ModAVD checkout --detach "$(cat scripts/macos-builder.sha)"
python3 -B ../ModAVD/ports/macos/manager/build.py --component-tag "$tag" --source "$PWD" --revision "$rev" --output "../ModAVDManager-$m-macos-arm64.zip"
```

代码 PR 以实际 head 构建，只在一次性克隆中生成本地合成 tag，复用正式版本的构建和打包步骤。Actions 试产物以 `preview-` 命名，ZIP 内部布局不变，只有 PR 预演允许上述固定构建器 SHA 指向尚未合入的主仓 PR：目标必须是 ModAVD/ModAVD 的 main，SHA 必须等于该开放 PR 的当前 head。过时的 head、不同目标和浮动 ref 均不行。若 squash 合并，请将 pin 换成实际进入 main 的提交。PR 不得发布。可用 `python -B -I -X utf8 scripts/test_component_release.py` 离线演练身份、重试、摘要和假发布。试产物或绿色组件测试都不表示已发布模拟器整包。

PR 同时需要 macOS 预演和原生测试时，`release.yml` 在同一台 `macos-15` 上先打包 PR head，再在独立目录中对合并提交执行 `go vet`、Darwin 依赖检查和 `go test`。仅需原生测试时，单独运行 `portable (macos-15)`。若 `assemble` 提示未记录到启动，请先查看 runner 队列和作业注解。缺少启动记录无法证明构建失败，也不能单凭它断定 runner 缺货。

macOS PR 另上传 `preview-macos-manager-reuse`。JSON 记录该次真实已签组件经固定装配器进入两个整包版本的管理器布局；它不是完整模拟器包，也没有下载 SDK。全量装配由主仓另用隔离 SDK 夹具验证。此 JSON 和夹具都不是 Release 附件。

仅 PR 预演会从实际 ZIP 启动并截取管理器主页。`preview-linux-manager-screenshot` 是独立 Xvfb、空根目录里管理器自己的 GTK/WebKit 窗口；`preview-macos-manager-screenshot` 仅使用合成的整包与核心版本记录，不含真实 SDK，并区分本地 Chrome 应用窗口、仅页面截图或抓取失败。不会上传整桌面、浏览器配置或任何正式 Release 附件；两张图都不是模拟器验收。
