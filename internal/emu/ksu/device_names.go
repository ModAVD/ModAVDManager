package ksu

import "modavd/internal/kernelsu"

// Separate from modavd_profile so existing installations keep their module.
// The archive is identical for all instances. A cold boot without these
// arguments restores image values even when another module still needs KSU.
const namesSuffix = "_device_names"
const namesVersion = "1"

// nextDeviceNamesScript also goes into the Windows module, next to nextDeviceProfileScript. The subshell keeps its
// settings from the rest of that hook.
const nextDeviceNamesScript = `
# Optional public CPU and GPU names, before zygote.
(
set -f
export LC_ALL=C
apply_name() {
  value=$(printf '%s' "$2" | /system/bin/base64 -d) || return 0
  [ "${#value}" -le 63 ] || return 0
  case "$value" in
    ""|[!A-Za-z0-9]*|*[!A-Za-z0-9\ ._\(\)+/-]*|*" ") return 0 ;;
  esac
  /data/adb/ksu/bin/resetprop -n "$1" "$value"
}
egl=$(getprop ro.hardware.egl)
for field in $(cat /proc/cmdline); do
  case "$field" in
    modavd.soc_manufacturer=*) apply_name ro.soc.manufacturer "${field#*=}" ;;
    modavd.soc_model=*) apply_name ro.soc.model "${field#*=}" ;;
    modavd.gl_vendor=*) [ "$egl" != angle ] || apply_name debug.angle.gl_vendor "${field#*=}" ;;
    modavd.gl_renderer=*) [ "$egl" != angle ] || apply_name debug.angle.gl_renderer "${field#*=}" ;;
  esac
done
)
`

func namesZip() ([]byte, error) {
	const props = "id=" + NextModuleID + namesSuffix + "\nname=ModAVD CPU and GPU names\nversion=" + namesVersion + "\nversionCode=" + namesVersion + "\nauthor=ModAVD\ndescription=Optional Android SoC and ANGLE display names\n"
	return zipNextFiles([]ModuleFile{{"module.prop", []byte(props)}, {"post-fs-data.sh", []byte("#!/system/bin/sh\n" + nextDeviceNamesScript)}})
}

func EnsureDeviceNames(g GuestIO, p kernelsu.Profile, dir string, trace Trace) (bool, error) {
	return ensureStockModule(g, p, dir, trace, stockModuleSpec{suffix: namesSuffix, version: namesVersion, archive: namesZip})
}
