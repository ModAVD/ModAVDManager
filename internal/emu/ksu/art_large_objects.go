package ksu

// The API 37 r08 x86_64 Play image uses a free-list large object space
// that reserves a second heap-sized low-address range for every app.
// Berberis executable allocations also need low addresses. Use ART's own
// on-demand mapped space instead; do not change the heap limit, translator
// or any app. The tested image is also the one supported by Next's bridge,
// but this setting applies to both the stock translator and that bridge.
// A new image must be verified before expanding the build guard.
//
// post-fs-data runs synchronously before zygote. resetprop -n is deliberate:
// normal property triggers can deadlock during this boot stage. The value
// is volatile, so omitting the hook on a later cold boot restores stock.
const NextARTLargeObjects = `
configure_art_large_objects() (
  [ "$(getprop ro.boot.qemu)" = 1 ] || [ "$(getprop ro.kernel.qemu)" = 1 ] || exit 0
  [ "$(uname -m)" = x86_64 ] &&
    [ "$(getprop ro.system.build.id)" = CE2A.260420.051.A2 ] &&
    [ "$(getprop ro.build.version.sdk)" = 37 ] &&
    [ "$(getprop ro.berberis.version)" = 16.0.0 ] &&
    [ "$(getprop ro.dalvik.vm.isa.arm64)" = x86_64 ] &&
    [ "$(getprop ro.enable.native.bridge.exec)" = 1 ] &&
    [ "$(getprop ro.dalvik.vm.native.bridge)" = libndk_translation.so ] || exit 0
  for key in init.svc.zygote init.svc.zygote_secondary; do
    phase=$(getprop "$key") || exit 1
    case "$phase" in ""|stopped) ;; *) exit 0 ;; esac
  done
  phase=$(getprop sys.boot_completed) || exit 1
  [ -z "$phase" ] || [ "$phase" = 0 ] || exit 0

  key=dalvik.vm.extra-opts
  old=$(getprop "$key") || exit 1
  # Respect an explicit policy even if its value is unknown to this version.
  case "$old" in *-XX:LargeObjectSpace=*) exit 0 ;; esac
  value=${old:+$old }-XX:LargeObjectSpace=map
  # Writable Android properties have a 91-byte value limit. Do not truncate.
  bytes=$(printf '%s' "$value" | wc -c) || exit 1
  [ "$bytes" -le 91 ] || exit 0

  rp=/data/adb/ksu/bin/resetprop
  [ -x "$rp" ] || exit 1
  # Another boot hook might have supplied options since the first read.
  current=$(getprop "$key") || exit 1
  [ "$current" = "$old" ] || exit 0
  "$rp" -n "$key" "$value" || exit 1
  [ "$(getprop "$key")" = "$value" ] || exit 1
  echo "<6>modavd: ART large objects mapped on demand" > /dev/kmsg
)
configure_art_large_objects || echo "<4>modavd: ART large object policy not confirmed" > /dev/kmsg
`
