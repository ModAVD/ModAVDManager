#!/system/bin/sh
# Windows Next, Android 17 Google Play r08. Replace the ARM64 translator for
# this boot only. Never mount over all of /system/bin, since a nosuid view
# there stops init from starting netd and reboots the guest.
MODDIR=${0%/*}
digest=@DIGEST@
entry=ro.dalvik.vm.native.bridge
stock=libndk_translation.so
bridge=libberberis_arm64.so
stock_sha=addd8524d98d8d2c8844a7881b05033616f3e03098bb9eb9c9c62a699e6ddd0e
runner=@RUNNER@
runner_sha=f545b08f7d7ce29597f602c427dccc006a5a86e703aa8a24188253189a6f3568
rules=/system/etc/binfmt_misc
fmt=/proc/sys/fs/binfmt_misc
rp=/data/adb/ksu/bin/resetprop
starting=$MODDIR/@STARTING@
result=$MODDIR/@RESULT@

# The manager asks for this exact component on every cold boot. Without the
# request (Google selected, execution bridge, an earlier failure) do nothing.
case " $(cat /proc/cmdline) " in
  *" @BOOTARG@$digest "*) ;;
  *) exit 0 ;;
esac

say() {
  echo "$(cat /proc/sys/kernel/random/boot_id) $*" > "$result"
  echo "<5>modavd: digitalis $*" > /dev/kmsg
}
# skip: nothing is mounted yet. bad: finish takes back what is.
skip() { say "$@"; exit 0; }
bad() { step=$1; exit 1; }

sha() {
  [ -f "$1" ] && [ ! -L "$1" ] && [ "$(sha256sum "$1" | cut -d' ' -f1)" = "$2" ]
}
label() {
  c=$(/system/bin/ls -Zd "$1" | awk 'NR == 1 { print $1 }')
  case "$c" in
    u:object_r:system_file:s0|u:object_r:system_lib_file:s0|u:object_r:system_linker_exec:s0) echo "$c" ;;
    *) return 1 ;;
  esac
}
# No mount at the path or below it. An unreadable table counts as one.
clear_at() {
  awk -v p="$1" '$5 == p || index($5, p "/") == 1 { bad = 1 } END { exit (!NR || bad) }' "$2"
}
own_overlay() {
  awk -v p="$1" -v s="lowerdir=$stage/$2:" '
    $5 == p { n++; if (index($0, " - overlay ") && index($0, s) && $6 ~ /(^|,)ro(,|$)/) own = 1 }
    index($5, p "/") == 1 { bad = 1 }
    END { exit (n != 1 || !own || bad) }' "$3"
}
own_runner() {
  awk -v p="$runner" '
    $5 == p { n++; if ($4 == "/runner" && index($0, " - tmpfs ") && $6 ~ /(^|,)ro(,|$)/) own = 1 }
    END { exit (n != 1 || !own) }' "$1"
}
rule_ok() {
  case "$1" in
    arm64_exe) magic=7f454c460201010000000000000000000200b7 ;;
    arm64_dyn) magic=7f454c460201010000000000000000000300b7 ;;
  esac
  [ -f "$fmt/$1" ] && [ ! -L "$fmt/$1" ] && grep -qx enabled "$fmt/$1" &&
    grep -qx "interpreter $runner" "$fmt/$1" && grep -qx 'flags: P' "$fmt/$1" &&
    grep -qx 'offset 0' "$fmt/$1" && grep -qx "magic $magic" "$fmt/$1"
}

if [ -e "$starting" ] || [ -L "$starting" ]; then
  skip interrupted
fi

# Never share a boot with the execution bridge or an existing mount.
[ -z "$(getprop ro.boot.modavd.bridge.games)" ] || skip conflict execution-bridge
for info in /proc/self/mountinfo /proc/1/mountinfo; do
  for point in /system/lib64 /system/bin/arm64 "$runner"; do
    clear_at "$point" "$info" || skip conflict "mount $point"
  done
done

[ "$(getprop ro.build.version.sdk)" = 37 ] &&
  [ "$(getprop ro.system.build.id)" = CE2A.260420.051.A2 ] &&
  [ "$(getprop ro.dalvik.vm.isa.arm64)" = x86_64 ] &&
  [ "$(getprop ro.enable.native.bridge.exec)" = 1 ] &&
  [ "$(getprop "$entry")" = "$stock" ] || skip unsupported image
case "$(getprop ro.berberis.is_2nd_native_bridge)" in
  ""|0|false) ;;
  *) skip unsupported second-bridge ;;
esac
[ -x "$rp" ] && [ -w "$fmt/register" ] && grep -qx enabled "$fmt/status" || skip unsupported environment
sha "/system/lib64/$stock" "$stock_sha" && sha "$runner" "$runner_sha" &&
  sha "$rules/arm64_exe" 8b200e96e4f2fbf8f081ce363864f8eb8f882517b206c9e33bb6803c5fb69a4a &&
  sha "$rules/arm64_dyn" 7279f4427ca4626f6fd6a8535827d94868b2882ec9963078e1b1a7a8eb20f0ca ||
  skip unsupported stock-files

step=unexpected
selected=
stage=
lib_on=
arm_on=
runner_on=
# Put the Google entry back before taking away anything it could still name.
finish() {
  trap - EXIT
  [ -z "$selected" ] || return 0
  if [ "$(getprop "$entry")" != "$stock" ]; then
    "$rp" -n "$entry" "$stock"
  fi
  if [ "$(getprop "$entry")" != "$stock" ]; then
    # Keep the views and the marker: the next cold boot stays on Google.
    say failed "$step" entry-not-restored
    exit 1
  fi
  clean=1
  if [ -n "$runner_on" ]; then umount "$runner" || clean=; fi
  if [ -n "$arm_on" ]; then umount /system/bin/arm64 || clean=; fi
  if [ -n "$lib_on" ]; then umount /system/lib64 || clean=; fi
  if [ -n "$stage" ]; then umount "$stage" && rmdir "$stage" || clean=; fi
  if [ -n "$clean" ]; then
    rmdir "$starting"
    say failed "$step"
  else
    say failed "$step" views-left
  fi
  exit 1
}

# From here on, a boot that never completes must not be tried again.
mkdir "$starting" || skip failed marker
fsync "$MODDIR" 2>/dev/null || sync
trap finish EXIT
umask 022

dir=$(mktemp -d /dev/.modavd-digitalis.XXXXXX) || bad stage
if ! mount -t tmpfs -o nodev,nosuid,mode=0700,size=64m modavd-digitalis "$dir"; then
  rmdir "$dir"
  bad stage
fi
stage=$dir
mkdir -p "$stage/arm64" "$stage/lib64/arm64" || bad stage
for pair in lib64:lib64 lib64/arm64:lib64/arm64 arm64:bin/arm64; do
  c=$(label "/system/${pair#*:}") && chcon "$c" "$stage/${pair%%:*}" || bad label
done
sha "$MODDIR/payload/SHA256SUMS" "$digest" || bad payload
# Starting a process takes about 1 ms here, and nine for each of about 70 files
# held up the boot for half a second. So: one cp per directory, one chcon per
# label and one sha256sum for all of them.
libs= arms= bins= run= refs= plain= exec= odd=
while read -r want name; do
  # Only these three places. The image keeps its own linker configuration,
  # init file and registration rules.
  src=$MODDIR/payload/$name
  case "$name" in
    # The names go into command lines. The manager takes the same ones.
    *[!A-Za-z0-9_@.+/-]*) odd=1; break ;;
    system/lib64/arm64/*) file=$stage/${name#system/}; ref=/system/lib64/arm64/libc.so; arms="$arms $src"; plain="$plain $file" ;;
    system/lib64/*) file=$stage/${name#system/}; ref=/system/lib64/$stock; libs="$libs $src"; plain="$plain $file" ;;
    system/bin/arm64/*) file=$stage/${name#system/bin/}; ref=/system/bin/arm64/linker64; bins="$bins $src"; exec="$exec $file" ;;
    @RUNNERFILE@) file=$stage/runner; ref=$runner; run=$src; exec="$exec $file" ;;
    *) continue ;;
  esac
  [ ! -e "/$name" ] || ref=/$name
  refs="$refs $ref"
  echo "$file $ref" >&3
  echo "$want  $file" >&4
done < "$MODDIR/payload/SHA256SUMS" 3> "$stage/files" 4> "$stage/sums"
[ -z "$odd" ] && [ -n "$libs" ] && [ -n "$arms" ] && [ -n "$bins" ] && [ -n "$run" ] || bad payload
cp $libs "$stage/lib64/" && cp $arms "$stage/lib64/arm64/" && cp $bins "$stage/arm64/" && cp "$run" "$stage/runner" &&
  chown 0:0 $plain $exec && chmod 0644 $plain && chmod 0755 $exec || bad payload
# Every file takes the label of the stock file it stands for.
/system/bin/ls -Zd $refs > "$stage/stock" || bad label
awk 'NR == FNR { c[$2] = $1; next } { print c[$2], $1 }' "$stage/stock" "$stage/files" > "$stage/labels" || bad label
left=$(($(wc -l < "$stage/files")))
for c in u:object_r:system_file:s0 u:object_r:system_lib_file:s0 u:object_r:system_linker_exec:s0; do
  set -- $(awk -v c="$c" '$1 == c { print $2 }' "$stage/labels")
  [ $# = 0 ] || chcon "$c" "$@" || bad label
  left=$((left - $#))
done
[ "$left" = 0 ] || bad label
sha256sum -c "$stage/sums" > /dev/null 2>&1 || bad payload
rm "$stage/files" "$stage/sums" "$stage/stock" "$stage/labels" || bad stage
[ -f "$stage/runner" ] && [ -f "$stage/lib64/$bridge" ] || bad payload
mount -t tmpfs -o remount,ro,nodev,nosuid modavd-digitalis "$stage" || bad stage

mount -t overlay -o "ro,nodev,nosuid,lowerdir=$stage/lib64:/system/lib64" overlay /system/lib64 || bad mount-lib64
lib_on=1
mount -t overlay -o "ro,nodev,nosuid,lowerdir=$stage/arm64:/system/bin/arm64" overlay /system/bin/arm64 || bad mount-arm64
arm_on=1
mount -o bind "$stage/runner" "$runner" || bad mount-runner
runner_on=1
mount -o remount,bind,ro,nodev,nosuid "$runner" || bad mount-runner
for info in /proc/self/mountinfo /proc/1/mountinfo; do
  own_overlay /system/lib64 lib64 "$info" && own_overlay /system/bin/arm64 arm64 "$info" &&
    own_runner "$info" || bad mount-check
done
for view in "" /proc/1/root; do
  sha "$view/system/lib64/$bridge" @LIBRARY_SHA@ && sha "$view$runner" @RUNNER_SHA@ || bad mount-check
done

# r08 registers these only after zygote, and only for its own library name.
# The rules keep the stock runner path, so they also stay right on rollback.
for f in arm64_exe arm64_dyn; do
  if [ ! -e "$fmt/$f" ] && [ ! -L "$fmt/$f" ]; then
    cat "$rules/$f" > "$fmt/register" || bad binfmt
  fi
  rule_ok "$f" || bad binfmt
done

"$rp" -n "$entry" "$bridge" && [ "$(getprop "$entry")" = "$bridge" ] || bad entry
selected=1
say selected
exit 0
