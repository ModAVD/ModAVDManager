package ksu

import (
	"fmt"
	"strings"

	"modavd/internal/emu/contract"
)

const stockRunner = "/system/bin/ndk_translation_program_runner_binfmt_misc_arm64"

func digitalisPostFS(digest string) string {
	return `#!/system/bin/sh
set -eu
cd "${0%/*}"
module=$(pwd)
case " $(cat /proc/cmdline) " in
  *" ` + contract.NextDigitalisBootArg + digest + ` "*) ;;
  *) exit 0 ;;
esac
[ ! -e "$module/booting" ] || exit 0
[ ! -e ` + NextModuleDir + ` ] || exit 0
[ ! -e ` + NextUpdateDir + ` ] || exit 0
[ "$(getprop ro.build.version.sdk)" = 37 ] || exit 0
[ "$(getprop ro.product.cpu.abi)" = x86_64 ] || exit 0
[ "$(getprop ro.dalvik.vm.isa.arm64)" = x86_64 ] || exit 0
property=ro.dalvik.vm.native.bridge
[ "$(getprop "$property")" = libndk_translation.so ] || exit 0
runner=` + stockRunner + `
formats=/proc/sys/fs/binfmt_misc
bb=/data/adb/ksu/bin/busybox
reset=/data/adb/ksu/bin/resetprop
[ -x "$bb" ] && [ -x "$reset" ] && [ -x "$runner" ] || exit 1
[ -d /system/bin/arm64 ] && [ -f /system/etc/ld.config.arm64.txt ] || exit 1
[ -f "$formats/register" ] || exit 1
stage="$module/staged"
mkdir -p "$stage"
mounted=""
rollback() {
  "$reset" -n "$property" libndk_translation.so || :
  for target in $mounted; do "$bb" umount "$target" || :; done
}
bind_ro() {
  "$bb" mount -o bind "$1" "$2"
  mounted="$2 $mounted"
  "$bb" mount -o remount,bind,ro "$2"
}
touch "$module/booting"
trap rollback EXIT
"$bb" mount -t tmpfs -o size=40M,mode=0755 tmpfs "$stage"
mounted="$stage"
(
  cd "$stage"
  "$bb" cp "$module/payload/SHA256SUMS" .
  echo "` + digest + `  SHA256SUMS" | "$bb" sha256sum -c -s -
  while read -r hash name; do
    "$bb" mkdir -p "${name%/*}"
    "$bb" cp "$module/payload/$name" "$name"
  done < SHA256SUMS
)
files="$stage/system"
chmod 755 "$files/lib64" "$files/lib64/arm64" "$files/bin/arm64" "$files/bin/arm64/"* "$files/bin/"berberis*
/system/bin/chcon -R u:object_r:system_lib_file:s0 "$files/lib64"
/system/bin/chcon -R u:object_r:system_file:s0 "$files/bin"
/system/bin/chcon u:object_r:system_linker_config_file:s0 "$files/etc/ld.config.arm64.txt"
"$bb" mount -o remount,ro "$stage"
(cd "$stage" && "$bb" sha256sum -c -s SHA256SUMS)
"$bb" mount -t overlay overlay -o "ro,lowerdir=$files/lib64:/system/lib64" /system/lib64
mounted="/system/lib64 $mounted"
[ -r /system/lib64/libberberis_arm64.so ]
bind_ro "$files/bin/arm64" /system/bin/arm64
bind_ro "$files/etc/ld.config.arm64.txt" /system/etc/ld.config.arm64.txt
bind_ro "$stage/` + digitalisRunner + `" "$runner"
for format in arm64_exe arm64_dyn; do
  [ -e "$formats/$format" ] || cat "/system/etc/binfmt_misc/$format" > "$formats/register"
  grep -qx "interpreter $runner" "$formats/$format"
done
"$reset" -n "$property" libberberis_arm64.so
[ "$(getprop "$property")" = libberberis_arm64.so ]
trap - EXIT
`
}

const digitalisCompleted = `#!/system/bin/sh
if [ -f "${0%/*}/booting" ]; then
  unlink "${0%/*}/booting"
fi
`

const digitalisCheck = `su 0 sh -c '
set -e
test "$(getprop ro.dalvik.vm.native.bridge)" = libberberis_arm64.so
set -- $(pidof zygote64)
test -n "$1"
grep -q "/libberberis_arm64[.]so" "/proc/$1/maps"
! grep -q "/libndk_translation[.]so" "/proc/$1/maps" || exit 1
cd "/proc/$1/root"
sha256sum ` + digitalisLibrary + " ." + stockRunner + `'`

func (bundle digitalisBundle) verify(guest GuestIO) error {
	result := guest.shell(digitalisCheck, 0)
	fields := strings.Fields(result.Out)
	if result.Code != 0 || len(fields) != 4 || fields[0] != bundle.library || fields[2] != bundle.runner {
		return fmt.Errorf("Digitalis bridge or ARM64 runner not confirmed in zygote64")
	}
	return nil
}
