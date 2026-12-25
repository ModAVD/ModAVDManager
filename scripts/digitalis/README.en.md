# ARM64 to x86-64 JIT optimizations

[简体中文](README.md)

Linux Next can run Digitalis through KernelSU on an Android 17 Google Play x86_64 instance. The Google translator is the default. Back up the instance and use a test device without personal data or signed-in accounts. KernelSU grants root to ADB shell. Apps have no grant by default. Some games may restrict this environment.

[revisions.sh](revisions.sh) pins Digitalis baseline `1f1efae` and candidate `2938070`, which includes [Digitalis #20](https://github.com/DigitalisX64/platform_frameworks_libs_binary_translation/pull/20). The manager uses the Android Bionic build. The glibc build at the end is for standalone testing.

## Build the Android 17 Native Bridge

Run from the manager repository root on Linux x86-64. Use Git, Bash, Python 3, patch, GNU coreutils, debugfs, fsck.erofs and the usual AOSP host build tools. Use a filesystem with space for the reduced AOSP source, two builds and the image downloads. Paths must have no whitespace. The upstream fetch commands download several gigabytes. Reuse the unmodified source tree and the two library directories in subsequent runs.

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

Both builds reuse one reduced AOSP source tree. The candidate uses the upstream fetcher to download only the pinned translator and replace its private copy. Each build runs the upstream host tests, then packages and verifies 74 artifacts under `bundle/`. The bundled `SOURCES.json` records the translator commit, packaging revision and input library hashes. The scripts neither flash a device nor replace files in an existing image.

The Android candidate also applies [lite-fp32.patch](lite-fp32.patch). It selects the existing Digitalis single-precision fused multiply-add implementation on FMA3 hosts to handle rounding, underflow and exception flags. The patch changes four instruction choices in the lite JIT. The heavy optimizer and the glibc build retain upstream behavior. [vk-layer-enumeration.patch](vk-layer-enumeration.patch) fixes a black screen at startup in apps that bundle a Vulkan layer. Packaging records the patch hashes in `SOURCES.json`.

## Try Digitalis on a stock Google Play instance

Follow the [Linux setup instructions](../../docs/en/linux.md) to prepare a dedicated root and a Google Play instance. Shut it down and install the three KernelSU files matching its kernel. Set `MODAVD_TEST_ROOT` to this root. Adjust the SDK path if it lives outside `sdk/`. Start with no existing `engine-next/digitalis` directory. Download the ZIP and `SHA256SUMS.txt` from the same [ModAVDDigitalis release](https://github.com/ModAVD/ModAVDDigitalis/releases) into an empty directory. In that directory, verify the ZIP before extracting it.

```sh
engine="$MODAVD_TEST_ROOT/sdk/emulator/engine-next"
sha256sum --ignore-missing -c SHA256SUMS.txt || exit 1
unzip ./*.zip
bundle=/path/to/digitalis  # extracted directory containing SHA256SUMS
(cd "$bundle" && sha256sum -c SHA256SUMS) || exit 1
mkdir "$engine/digitalis"
cp -a "$bundle/." "$engine/digitalis/"
```

Set both options under the existing `[guest]` section of the instance's `modavd.toml`. The default device profile works. No KernelSU Manager app is needed.

```toml
[guest]
next_kernelsu = "on"
next_translator = "digitalis"
```

Cold boot through the manager. It computes the SHA-256 of `SHA256SUMS`, verifies each listed file and packages only listed files in the `modavd_digitalis` module. With Digitalis explicitly selected, an unavailable package manifest, missing entry or digest mismatch still requires every listed file to pass verification. The manager then labels the build `custom` and logs a warning at startup. A first install or component change triggers one extra cold boot. Each activation checks the boot argument and guest files before mounting read-only libraries, ARM64 linker configuration and the program runner. The manager checks the library loaded by `zygote64` and the runner against the expected hashes. This Linux mode omits the execution bridge and Google translator patches.

If verification fails, check the build and component directory. Leave disabled, pending-removal or mismatched modules intact. Set `next_translator = "google"` or `"auto"` and cold boot to restore Google, even if a device profile still requires KernelSU. To restore the stock boot image, also select the default device profile and set `next_kernelsu = "off"`. The retained guest module leaves the system image intact.

## Measure Android CPU performance

Use the same instance, image, CPU, memory, resolution and GPU settings for both runs. Cold boot with Google first. Set `PRIVATE_ADB_PORT` to the private ADB server port and `SERIAL` to the emulator serial or loopback address listed by that server. The script rejects port 5037.

```sh
bridge="$bundle/system/lib64/libberberis_arm64.so"
python3 -I "$d/workloads/android.py" --bin-dir "$work/cpu" --processes 7 \
    -P "$PRIVATE_ADB_PORT" -s "$SERIAL" --translator google --output "$work/base.json"
```

Switch to Digitalis and cold boot. The runner checks the translator and test binary hashes before alternating both architectures in a temporary directory.

```sh
python3 -I "$d/workloads/android.py" --bin-dir "$work/cpu" --processes 7 \
    -P "$PRIVATE_ADB_PORT" -s "$SERIAL" --translator digitalis --bridge "$bridge" \
    --baseline "$work/base.json" --output "$work/candidate.json"
python3 -B -I "$d/workloads/test_android.py"
```

The five single-threaded tasks use AOSP zlib compression and decompression, Bionic filename matching, unsigned varint decoding and grid search. Both ABIs use the same input, Clang version and optimization level. Each process runs ten trials. All outputs must agree, including the two warmups. The script averages the remaining durations for each task and takes the geometric mean of the five throughput ratios. `ARM gain` compares translated throughput with the baseline. `ARM/x64` compares it with native x86-64 in the same image. `x64 gain` shows drift in the native control. These ratios do not predict a game's average FPS.

For multiple cold starts, alternate baseline and candidate runs. Save each measurement under a new name such as `base-1.json` or `candidate-1.json` and point `--baseline` at the matching baseline. These commands recompute the means from all timed samples. Merging rejects different bridges or binaries within a group and any output mismatch across architectures. To avoid double counting, `--merge` expects individual runs. It rejects previously pooled inputs and multiple links to the same file.

```sh
python3 -I "$d/workloads/android.py" --merge "$work"/base-[0-9]*.json \
    --output "$work/base-all.json"
python3 -I "$d/workloads/android.py" --merge "$work"/candidate-[0-9]*.json \
    --baseline "$work/base-all.json" --output "$work/candidate-all.json"
```

## Check fused multiply-add accuracy

Install a static AArch64 user-mode QEMU and adb on Linux. Use the same candidate instance. The script compares the entire destination vector register and FPSR for 65,536 inputs. It covers scalar, vector and indexed operations, overlapping operands, all four rounding directions, flush-to-zero and default NaN modes.

```sh
QEMU_AARCH64=qemu-aarch64-static ADB=adb \
    "$d/workloads/check-fma.sh" "$candidate/aosp" "$bridge" \
    "$PRIVATE_ADB_PORT" "$SERIAL"
```

## Reproduce on Linux

Use a dedicated [Droiduin](https://github.com/allenguarnes/droiduin/tree/0c0841ffd1cdd9133c1eb4e3ae12023be3491f6b/bridge) checkout. Install Git, curl, GNU Make, patch, Python 3, Clang, llvm-ar, static libc++ and libc++abi. Validation used Clang 23.1.7 and Zig 0.13.0. Put the toolchain on PATH and set LIBCXX to the prefix containing `include/c++/v1`, `lib/libc++.a` and `lib/libc++abi.a`. Use paths without spaces.

Run from the manager repository root. The initial build downloads Droiduin's pinned inputs. The variants share a download cache and have separate source and build directories.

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

The script selects each Digitalis commit before Droiduin applies its glibc compatibility changes. Both builds run host tests for the two JITs. The candidate also runs the spill, copy and local optimizer tests. The script compares the input and output IR byte for byte across builds. Rerun this part with `"$d/measure.sh" "$work"`. Each synthetic block contains 193 instructions and accesses eight guest slots. Each process warms up on 100 blocks and times only local guest access elimination on 1,000 fresh blocks. The result is the median of process means across seven alternating pairs. This isolates a single compiler pass.

The program benchmark builds the same [C source](workloads/cpu.c) for baseline ARM64 and native x64 with `-mcpu=native`. It rotates native, baseline and candidate runs and checks all 30 iterations per process. After discarding 10 warmup iterations it takes the median per process, then the median across processes. Relative throughput equals native time divided by translated time. Raw data and binary hashes go to `$work/comparison.json`. These CPU workloads exclude the Android graphics stack and cannot predict game frame rates.

For full host tests run `baseline/bin/berberis_arm64_host_tests` and `candidate/bin/berberis_arm64_host_tests` in the comparison directory. In the validation environment both variants failed `GuestThreadManager.GlibcHostStaticTlsIsPerThreadTid` with zero where the test expected a thread ID.

## Mixed integer workload

[CoreMark](https://github.com/eembc/coremark#run-rules) combines list traversal, matrices, state transitions and checksums. After the build above, use Zig 0.13.0 to compile for both architectures. The example runs the performance and validation seeds once each. Check each run for `Correct operation validated` and a duration of at least 10 seconds. For a comparison, rotate the order over three performance runs and take the median of `Iterations/Sec`. The baseline is unmodified Digitalis.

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
