# 管理器组件发版

[中文](component-release.md) | [English](component-release.en.md)

管理器版本 **M** 和 ModAVD 整包版本 **B** 各自递增，单独发管理器不会升级已安装的整包。`internal/buildinfo/buildinfo.go` 里的版本号只用于开发构建，发版时不用改。

组件构建在临时源码副本中写入版本号。标签推送和手动重试同时将 `ReleaseBuild` 设为 `true`，供使用统计区分正式版和开发版。PR 预览和本地源码构建保留 `false`。

## 发版

1. 把代码合入组织仓库的 `main`。
2. 在 `main` 的提交上打 `vX.Y.Z` 标签并推送到组织仓库：

   ```sh
   git tag vX.Y.Z <提交>
   git push <组织仓库的 remote> vX.Y.Z
   ```

3. 等 [release 工作流](../.github/workflows/release.yml)跑完。它构建并验收各平台的 ZIP，生成双语说明和 `SHA256SUMS.txt`，然后发布 Release。

- 版本号必须大于所有已有标签，每段为 0 至 65535，不加前导零。
- 标签推送后版本号就已占用，发版失败也一样。不要移动或删除标签。需要改代码才能修好时，合入后换新的版本号发。
- `scripts/macos-builder.sha` 必须写着已合入 ModAVD `main` 的一个完整提交，否则不能发版，关闭 macOS 构建也一样。
- Windows x64 构建失败时不发布。macOS arm64 或 Linux x64 构建失败时照常发布，说明里会写明缺哪个平台。
- 双语说明从上一次已发布的管理器 Release 算起，取这之后新增的 `changelog.d/` 条目。
- 已发布的附件不能补传或替换。
- macOS 附件只有 ad-hoc 签名，没有 Developer ID 签名和公证。
- Linux 附件里有两个图形程序：`modavd-gui` 带 GTK 窗口，加 `--no-window` 也要有 WebKitGTK 4.1 才能启动；`modavd-gui-browser` 不依赖 GTK。ModAVD 的 Linux 整包自带 FlutterUI，要把 `modavd-gui-browser` 改名为 `modavd-gui` 放进整包，不然没装 WebKitGTK 的用户更新后打不开管理器。

## 某个平台卡住

1. 取消原来的运行，确认这个标签还没有 Release。
2. 从 `main` 手动运行 `release` 工作流，`tag` 填原来的标签，把卡住的平台对应的 `build_macos` 或 `build_linux` 设为 false。

## 本地复建

需要 Python 3.11 以上、`go.mod` 的 `toolchain` 行指定的 Go，以及带标签的克隆。输出文件不能已经存在。

Windows x64（PowerShell 7）。脚本在两份独立的工作树里各构建一次，两次的 EXE 和 ZIP 必须逐字节相同：

```powershell
$tag = 'v1.5.0'
git checkout --detach $tag
$rev = git rev-parse HEAD
$m = $tag.Substring(1)
./scripts/component-release.ps1 -Version $m -SourceSHA $rev -OutputZip "../ModAVDManager-$m-win-x64.zip"
```

Linux x64。使用 Ubuntu 24.04，先安装 [release.yml](../.github/workflows/release.yml) 的 `linux` 作业列出的软件包，并允许免密码执行 `sudo chroot`：

```sh
tag=v1.5.0
git checkout --detach "$tag"
rev=$(git rev-parse HEAD); m=${tag#v}
python3 -B -I scripts/build_component.py linux-x64 --version "$m" --revision "$rev" --output "../ModAVDManager-$m-linux-x64.zip"
```

macOS arm64。需要 Apple Silicon 和 Xcode 命令行工具，并在旁边准备一份 ModAVD 克隆：

```sh
tag=v1.5.0
git checkout --detach "$tag"
rev=$(git rev-parse HEAD); m=${tag#v}
git -C ../ModAVD checkout --detach "$(cat scripts/macos-builder.sha)"
python3 -B ../ModAVD/ports/macos/manager/build.py --component-tag "$tag" --source "$PWD" --revision "$rev" --output "../ModAVDManager-$m-macos-arm64.zip"
```

## PR 预演

代码 PR 按改动范围用同样的步骤构建各平台的 ZIP，还会附上 Linux 和 macOS 管理器主页的截图。`preview-` 开头的 Actions 产物是测试产物，不会发布。

PR 里的 `scripts/macos-builder.sha` 可以指向一个目标为 ModAVD `main` 的开放 PR，填它当前的 head。那个 PR 合入后，换成实际进入 `main` 的提交。

离线测试发版脚本：

```sh
python -B -I -X utf8 scripts/test_component_release.py
```
