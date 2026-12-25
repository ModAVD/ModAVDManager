# ARM64 到 x86-64 的 JIT 优化

[English](README.en.md)

Linux Next 的 Android 17 Google Play x86_64 实例可以通过 KernelSU 试用 Digitalis。默认使用 Google 转译器。测试前请备份实例，避免使用有个人数据或已登录账号的实例。开启 KernelSU 会给 ADB shell 提供 root 权限，默认不给应用授权。部分游戏可能限制这种环境。

[revisions.sh](revisions.sh) 固定了原版 Digitalis `1f1efae` 和已包含 [Digitalis #20](https://github.com/DigitalisX64/platform_frameworks_libs_binary_translation/pull/20) 的候选版 `2938070`。管理器只使用 Android 的 Bionic 构建。文末的 glibc 构建用于独立测试。

## 构建 Android 17 原生桥

在 Linux x86-64 上从管理器仓库根目录执行。需要 Git、Bash、Python 3、patch、GNU coreutils、debugfs、fsck.erofs 及常规 AOSP 编译工具。为精简的 AOSP 源码、两份构建目录和镜像下载预留磁盘空间。路径不能包含空白字符。上游下载命令需要数 GB 流量，后续可以复用未修改的源码目录和两份依赖库目录。

```sh
set -eu
d="$PWD/scripts/digitalis"
. "$d/revisions.sh"
work=$(mktemp -d "$HOME/digitalis.XXXXXX")
tools="$work/digitalis_prebuilts"
git clone https://github.com/DigitalisX64/digitalis_prebuilts.git "$tools"
git -C "$tools" checkout --detach 631dc9b3fae1a55bff2aa9f67bc546a09c3365fc
python3 "$tools/scripts/fetch_source.py" --android android17 --jobs 4 \
    --top "$work/src" --bt-ref "$digitalis_base"
python3 "$tools/scripts/fetch_aosp_libs.py" --android android17 \
    --framework-out "$work/framework" --guest-out "$work/guest"
"$d/build-android.sh" --baseline "$tools" "$work/src" "$work/framework" "$work/guest" "$work"
"$d/build-android.sh" "$tools" "$work/src" "$work/framework" "$work/guest" "$work"
base=$(echo "$work"/digitalis-baseline.*)
candidate=$(echo "$work"/digitalis-candidate.*)
"$d/workloads/build-android.sh" "$base/aosp" "$work/cpu"
```

两次构建复用同一份精简 AOSP 源码。优化版通过上游下载工具单独拉取固定版本的转译器，只替换工作目录中的副本。每次构建都执行上游宿主测试，然后将 74 项产物打包到 `bundle/` 并校验。包内的 `SOURCES.json` 记录了转译器提交号、打包工具版本和输入库的哈希。脚本不会刷机或改写现有镜像。

Android 候选版还应用 [lite-fp32.patch](lite-fp32.patch)。它让轻量 JIT 在支持 FMA3 的宿主上也使用 Digitalis 已有的单精度融合乘加实现，处理舍入、下溢和异常标志。补丁仅影响轻量 JIT 的四处指令选择。高级优化器和 glibc 构建保持上游行为。[vk-layer-enumeration.patch](vk-layer-enumeration.patch) 修复自带 Vulkan 插件的应用启动黑屏。打包时在 `SOURCES.json` 记录补丁哈希。

## 在原版 Google Play 实例上试用

按[管理器的 Linux 说明](../../docs/zh/linux.md)准备专用根目录和 Google Play 实例，关机后安装与内核匹配的三个 KernelSU 文件。以下命令假设 `MODAVD_TEST_ROOT` 指向该根目录，SDK 位于其 `sdk/` 下。若单独配置了 SDK，请改用实际路径。先确认 `engine-next/digitalis` 不存在。从同一次 [ModAVDDigitalis 发布](https://github.com/ModAVD/ModAVDDigitalis/releases)的附件中下载 ZIP 和 `SHA256SUMS.txt` 到空目录。在该目录中先核对 ZIP，验证通过后再解压。

```sh
engine="$MODAVD_TEST_ROOT/sdk/emulator/engine-next"
sha256sum --ignore-missing -c SHA256SUMS.txt || exit 1
unzip ./*.zip
bundle=/path/to/digitalis  # 解压后含有 SHA256SUMS 的目录
(cd "$bundle" && sha256sum -c SHA256SUMS) || exit 1
mkdir "$engine/digitalis"
cp -a "$bundle/." "$engine/digitalis/"
```

在该实例 `modavd.toml` 已有的 `[guest]` 下设置以下两项。保留默认机型也能使用。无需安装 KernelSU 管理应用。

```toml
[guest]
next_kernelsu = "on"
next_translator = "digitalis"
```

用管理器冷启动实例。管理器计算 `SHA256SUMS` 本身的 SHA-256，逐项核对所列文件，仅将清单内的文件打入 `modavd_digitalis` 模块。显式选择 Digitalis 后，如果整包清单不可用、缺少组件记录或摘要不符，管理器仍会逐项核验文件，核验通过后标为 `custom` 并在启动时警告。首次安装或更换组件时会自动再冷启动一次。每次启用都要验证开机参数和客体文件，挂载只读的库、ARM64 链接器配置和程序加载器。管理器核对 `zygote64` 加载的库和程序加载器的哈希。Linux 的这一模式不安装执行桥或 Google 转译器补丁。

如果校验失败，请检查构建和组件目录。不要覆盖已禁用、待删除或版本不匹配的模块。改回 `next_translator = "google"` 或 `"auto"` 并冷启动即可恢复 Google。即使因机型预设继续加载 KernelSU，Digitalis 也不会生效。要恢复原始启动镜像，另将机型改回默认并将 `next_kernelsu` 设为 `"off"`。保留的客体模块不会修改系统镜像。

## 测量 Android 上的 CPU 性能

同一实例、同一镜像，保持 CPU、内存、分辨率和 GPU 设置不变。先用 Google 冷启动。将 `PRIVATE_ADB_PORT` 设为专用 ADB 服务端口，`SERIAL` 设为该服务实际列出的模拟器序列号或本地回环地址。脚本拒绝默认端口 5037。

```sh
bridge="$bundle/system/lib64/libberberis_arm64.so"
python3 -I "$d/workloads/android.py" --bin-dir "$work/cpu" --processes 7 \
    -P "$PRIVATE_ADB_PORT" -s "$SERIAL" --translator google --output "$work/base.json"
```

切到 Digitalis 并冷启动。脚本先核对转译库和测试程序的哈希，再在临时目录中交替运行两种架构。

```sh
python3 -I "$d/workloads/android.py" --bin-dir "$work/cpu" --processes 7 \
    -P "$PRIVATE_ADB_PORT" -s "$SERIAL" --translator digitalis --bridge "$bridge" \
    --baseline "$work/base.json" --output "$work/candidate.json"
python3 -B -I "$d/workloads/test_android.py"
```

五项单线程负载为 AOSP zlib 压缩和解压、Bionic 文件名匹配、无符号变长整数解码和网格寻路。两个架构使用相同的数据、Clang 版本和优化级别。每进程跑 10 次，包含两次预热在内的全部输出都必须一致。每项对预热后的耗时取算术平均，再对五项吞吐比取几何平均。`ARM gain` 表示相对原版的转译吞吐变化，`ARM/x64` 表示转译吞吐占同镜像原生 x86-64 的比例，`x64 gain` 显示原生对照的波动。实际游戏的平均帧率需要另测。

多轮冷启动时，按原版和候选版交替运行上面的命令。每次分别用 `base-1.json`、`candidate-1.json` 等独立文件名保存，并让 `--baseline` 指向对应的原版结果。以下命令从每轮原始耗时重新计算均值，保留全部计时样本。同组若混入其他转译库或程序，或两架构输出不一致，合并会失败。为避免重复计数，`--merge` 只接受每次独立运行的文件，拒绝已经合并的结果和同一文件的多个链接。

```sh
python3 -I "$d/workloads/android.py" --merge "$work"/base-[0-9]*.json \
    --output "$work/base-all.json"
python3 -I "$d/workloads/android.py" --merge "$work"/candidate-[0-9]*.json \
    --baseline "$work/base-all.json" --output "$work/candidate-all.json"
```

## 核对融合乘加的精度

在 Linux 上安装静态的 AArch64 用户态 QEMU 和 adb。接着使用同一台候选版测试实例。脚本对 65,536 组输入比较整个目标向量寄存器和 FPSR。测试覆盖标量、向量、按元素乘加、源与目标重叠、四种舍入方向、非规格化数刷新和默认 NaN 模式。

```sh
QEMU_AARCH64=qemu-aarch64-static ADB=adb \
    "$d/workloads/check-fma.sh" "$candidate/aosp" "$bridge" \
    "$PRIVATE_ADB_PORT" "$SERIAL"
```

## 复测 Linux 版本

使用独立的 [Droiduin](https://github.com/allenguarnes/droiduin/tree/0c0841ffd1cdd9133c1eb4e3ae12023be3491f6b/bridge) 检出目录。需要 Git、curl、GNU Make、patch、Python 3、Clang、llvm-ar、静态 libc++ 和 libc++abi。验证时使用 Clang 23.1.7 和 Zig 0.13.0。工具链放入 PATH，LIBCXX 指向含 `include/c++/v1` 及 `lib/libc++.a`、`lib/libc++abi.a` 的前缀。路径不能含空格。

在管理器仓库根目录执行。首次运行会按 Droiduin 的固定版本下载依赖。脚本只共享下载缓存，为两版分别导出源文件和构建目录。

```sh
tmp=$(mktemp -d)
git clone https://github.com/allenguarnes/droiduin.git "$tmp/droiduin"
git -C "$tmp/droiduin" checkout --detach 0c0841ffd1cdd9133c1eb4e3ae12023be3491f6b
d=scripts/digitalis
LIBCXX=/path/to/libcxx "$d/build.sh" "$tmp/droiduin"
work=$(echo "$tmp"/droiduin/target/bridge/compare.*)
ulimit -c 0
"$d/workloads/build.sh" "$work"
python3 -B "$d/workloads/run.py" "$work" --runs 11
```

脚本先选择 Digitalis 提交，再由 Droiduin 应用 glibc 兼容改动。构建时自动运行两级 JIT 的宿主测试，优化版还会运行寄存器溢出、拷贝和局部优化器测试。两版的输入和输出中间表示会逐字节比较。可用 `"$d/measure.sh" "$work"` 单独重测。合成块含 193 条指令，访问 8 个客体槽位。每个进程先预热 100 个块，再对 1,000 个新块单独计时局部访问消除阶段，取七对交替进程均值的中位数。该时间只覆盖一个编译阶段。

程序测试使用同一份 [C 源码](workloads/cpu.c)，ARM64 采用基准指令集，原生 x64 使用 `-mcpu=native`。原生、基线和优化版轮换执行，每个进程运行 30 轮，全部校验结果，去掉前 10 轮后取中位数，再取各进程的中位数。吞吐占比等于原生耗时除以转译耗时。数据和二进制哈希写入 `$work/comparison.json`。这些 CPU 负载不含 Android 图形栈，不能推算游戏帧率。

全量宿主测试可分别运行 `baseline/bin/berberis_arm64_host_tests` 和 `candidate/bin/berberis_arm64_host_tests`。验证环境中两个版本都在 `GuestThreadManager.GlibcHostStaticTlsIsPerThreadTid` 失败，返回 0 而测试预期为线程 ID。

## 混合整数负载

[CoreMark](https://github.com/eembc/coremark#run-rules) 在同一个程序里测试链表、矩阵、状态机和校验。接续前面的构建步骤，使用 Zig 0.13.0 生成两个架构的二进制。下面各执行一次性能和验证种子。确认每次输出 `Correct operation validated` 且耗时至少 10 秒。正式比较时，将性能种子的执行顺序轮换三次，按 `Iterations/Sec` 取中位数。基线为未修改的 Digitalis。

```sh
git clone https://github.com/eembc/coremark.git "$tmp/coremark"
git -C "$tmp/coremark" checkout --detach 96a71e474305e2ba177bcc5427a46f5429582bc8
(
  set -eu
  cd "$tmp/coremark"
  md5sum -c coremark.md5
  for arch in aarch64 x86_64; do
    opts="-target $arch-linux-musl -O3 -static -fno-pie -no-pie"
    if [ "$arch" = x86_64 ]; then opts="$opts -mcpu=native"; fi
    zig cc $opts -Ilinux -Iposix -I. -DITERATIONS=0 -DPERFORMANCE_RUN=1 \
      "-DFLAGS_STR=\"$opts\"" core_list_join.c core_main.c core_matrix.c core_state.c \
      core_util.c posix/core_portme.c -o "$work/coremark-$arch"
  done
)
for seed in 0 0x3415; do
  "$work/coremark-x86_64" "$seed" "$seed" 0x66 600000 7 1 2000
  for variant in baseline candidate; do
    LD_LIBRARY_PATH="$work/$variant/lib" "$work/$variant/bin/berberis_program_runner_arm64" \
      "$work/coremark-aarch64" "$seed" "$seed" 0x66 240000 7 1 2000
  done
done
```
