#!/usr/bin/env bash
# Differential check on a dedicated Digitalis AVD. No APK or root needed.
set -euo pipefail
if (( $# != 4 )); then
    echo "usage: $0 BUILT_AOSP BRIDGE_SO PRIVATE_ADB_PORT EMULATOR_SERIAL" >&2
    exit 2
fi
here=$(cd -- "$(dirname -- "$0")" && pwd -P)
aosp=$(cd -- "$1" && pwd -P)
if [[ ! -f $2 || ! $3 =~ ^[1-9][0-9]{3,4}$ || ! $4 =~ ^(emulator-|127\.0\.0\.1:)[0-9]{4,5}$ ]] ||
        (( $3 < 1024 || $3 > 65535 || $3 == 5037 )); then
    echo "provide the bridge library, a private adb port and an emulator serial" >&2
    exit 2
fi
adb_cmd=("${ADB:-adb}" -H 127.0.0.1 -P "$3" -s "$4")
avd_adb() { "${adb_cmd[@]}" "$@"; }
digest() { sha256sum -- "$1" | cut -d' ' -f1; }
[[ $(avd_adb shell getprop ro.dalvik.vm.native.bridge) == libberberis_arm64.so ]]
[[ $(avd_adb shell getprop ro.build.version.sdk) == 37 ]]
[[ $(avd_adb shell sha256sum /system/lib64/libberberis_arm64.so | cut -d' ' -f1) == "$(digest "$2")" ]]

tmp=$(mktemp -d)
remote=
cleanup() {
    if [[ $remote =~ ^/data/local/tmp/fpcheck\.[a-zA-Z0-9]{6}$ ]]; then
        avd_adb shell rm -f "$remote/test" "$remote/result" || true
        avd_adb shell rmdir "$remote" || true
    fi
    rm -f -- "$tmp/reference" "$tmp/guest" "$tmp/expected" "$tmp/actual"
    rmdir -- "$tmp"
}
trap cleanup EXIT
cc=$aosp/prebuilts/clang/host/linux-x86/clang-r584948b/bin/clang-real
libc=$aosp/out/soong/.intermediates/bionic/libc/libc/android_native_bridge_arm64_armv8-a_shared_current/libc.so
flags=(-O2 -std=gnu11 -ffreestanding -fno-stack-protector -nostdlib -fuse-ld=lld -Wl,-e,_start)
"$cc" "${flags[@]}" --target=aarch64-linux-gnu -static "$here/fma-check.c" -o "$tmp/reference"
"$cc" "${flags[@]}" --target=aarch64-linux-android37 -fPIE -pie \
    -Wl,--dynamic-linker,/system/bin/linker64,--no-as-needed "$here/fma-check.c" "$libc" -o "$tmp/guest"
"${QEMU_AARCH64:-qemu-aarch64-static}" "$tmp/reference" >"$tmp/expected"
[[ $(wc -c <"$tmp/expected") == 1310720 ]]

remote=$(avd_adb shell mktemp -d /data/local/tmp/fpcheck.XXXXXX)
[[ $remote =~ ^/data/local/tmp/fpcheck\.[a-zA-Z0-9]{6}$ ]]
avd_adb push "$tmp/guest" "$remote/test"
[[ $(avd_adb shell sha256sum "$remote/test" | cut -d' ' -f1) == "$(digest "$tmp/guest")" ]]
avd_adb shell chmod 700 "$remote/test"
avd_adb shell "$remote/test >$remote/result"
avd_adb pull "$remote/result" "$tmp/actual"
cmp "$tmp/expected" "$tmp/actual"
echo "65536 FMA results and FPSR values match, sha256 $(digest "$tmp/actual")"
