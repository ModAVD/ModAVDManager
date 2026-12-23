#!/usr/bin/env bash
# Use the API 37 headers, clang and zlib already present in the Digitalis checkout.
set -euo pipefail
if (( $# != 2 )); then
    echo "usage: $0 BUILT_AOSP OUTPUT_DIR" >&2
    exit 2
fi
here=$(cd -- "$(dirname -- "$0")" && pwd -P)
aosp=$(cd -- "$1" && pwd -P)
tool=$aosp/prebuilts/clang/host/linux-x86/clang-r584948b/bin
libs=$aosp/out/soong/.intermediates/bionic/libc/libc
mkdir -p -- "$2"
cd -- "$2"
z=$aosp/external/zlib
b=$aosp/bionic/libc
export TMPDIR=$PWD
for arch in aarch64 x86_64; do
    kernel=arm64
    libc=$libs/android_native_bridge_arm64_armv8-a_shared_current/libc.so
    if [[ $arch == x86_64 ]]; then
        kernel=x86
        libc=$libs/android_x86_64_shared_current/libc.so
    fi
    # Link zlib and fnmatch into each test binary, not the Android host's libz or fnmatch.
    "$tool/clang-real" --target="$arch-linux-android37" -fuse-ld=lld -std=gnu11 -O3 \
        -fPIE -pie -fno-stack-protector -nostdlib -Wl,-e,_start,--dynamic-linker,/system/bin/linker64 \
        -nostdlibinc -isystem "$b/include" -isystem "$b/kernel/uapi/asm-$kernel" \
        -isystem "$b/kernel/uapi" -isystem "$b/kernel/android/uapi" -I"$z" \
        -DHAVE_HIDDEN -DZLIB_CONST -DCHROMIUM_ZLIB_NO_CASTAGNOLI -DDEFLATE_CHUNK_WRITE_64LE \
        -Dfnmatch=mix_fnmatch -Wno-deprecated-non-prototype \
        "$z"/{adler32,compress,crc32,deflate,inffast,inflate,inftrees,trees,uncompr,zutil}.c \
        "$b/upstream-openbsd/lib/libc/gen/fnmatch.c" "$here/mix.c" "$libc" -o "mix-$arch"
done
