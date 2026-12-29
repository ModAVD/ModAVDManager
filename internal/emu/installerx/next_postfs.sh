#!/system/bin/sh
# Windows Next, Android 17 Google Play r08. Put InstallerX-Revived in the place
# of the stock package installer, for this boot only.
#
# Android refuses to start with no system installer or with two of them, and
# with a privileged app whose permissions are not on the allowlist. So the
# allowlist goes in first, which does nothing by itself, and one mount then
# takes the stock installer away and adds the new one.
MODDIR=${0%/*}
id=@ID@
stock=GooglePackageInstaller
name=InstallerXRevived
xml=privapp-permissions-@PACKAGE@.xml
apps=/system/priv-app
perms=/system/etc/permissions
starting=$MODDIR/@STARTING@
result=$MODDIR/@RESULT@

# The manager asks for this exact module on every cold boot. Without the
# request (another choice, an older manager, an earlier failure) do nothing.
case " $(cat /proc/cmdline) " in
  *" @BOOTARG@$id "*) ;;
  *) exit 0 ;;
esac

say() {
  echo "$(cat /proc/sys/kernel/random/boot_id) $*" > "$result"
  echo "<5>modavd: installer $*" > /dev/kmsg
}
# skip: nothing is mounted yet. bad: finish takes back what is.
skip() { say "$@"; exit 0; }
bad() { step=$1; exit 1; }
save() { fsync "$1" 2>/dev/null || sync; }

sha() {
  [ -f "$1" ] && [ ! -L "$1" ] && [ "$(sha256sum "$1" | cut -d' ' -f1)" = "$2" ]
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

# A boot that crashed or hung with the module is not tried again. One that was
# cut short before that (closed, or a power failure) says little: only after
# three in a row does one boot keep the stock installer, and then the count
# starts afresh (boot-completed.sh).
if [ -e "$starting" ] || [ -L "$starting" ]; then
  [ -d "$starting" ] && [ ! -e "$starting/failed" ] || skip interrupted
  mkdir "$starting/again" || mkdir "$starting/again/again" || skip unfinished
else
  mkdir "$starting" || skip failed marker
fi
save "$MODDIR"

step=unexpected
selected=
stage=
perms_on=
apps_on=
finish() {
  trap - EXIT
  [ -z "$selected" ] || return 0
  clean=1
  if [ -n "$apps_on" ]; then umount "$apps" || clean=; fi
  if [ -n "$perms_on" ]; then umount "$perms" || clean=; fi
  if [ -n "$stage" ]; then umount "$stage" && rmdir "$stage" || clean=; fi
  if [ -n "$clean" ]; then
    rm -rf "$starting"
    say failed "$step"
  else
    # Keep the marker: the next cold boot has the stock installer.
    touch "$starting/failed"
    say failed "$step" views-left
  fi
  exit 1
}
unsupported() {
  rm -rf "$starting"
  skip "$@"
}

for info in /proc/self/mountinfo /proc/1/mountinfo; do
  for point in "$apps" "$perms"; do
    clear_at "$point" "$info" || unsupported conflict "mount $point"
  done
done
[ "$(getprop ro.build.version.sdk)" = 37 ] &&
  [ "$(getprop ro.system.build.id)" = CE2A.260420.051.A2 ] || unsupported unsupported image
[ -f "$apps/$stock/$stock.apk" ] && [ ! -e "$apps/$name" ] && [ ! -e "$perms/$xml" ] ||
  unsupported unsupported stock-files

trap finish EXIT
umask 022
dir=$(mktemp -d /dev/.modavd-installer.XXXXXX) || bad stage
if ! mount -t tmpfs -o nodev,nosuid,mode=0700,size=32m modavd-installer "$dir"; then
  rmdir "$dir"
  bad stage
fi
stage=$dir
# The new folder is as old as this boot, never older than what the package
# manager keeps parsed from another version at the same path.
mkdir -p "$stage/apps/$name" "$stage/perms" &&
  cp "$MODDIR/$name.apk" "$stage/apps/$name/$name.apk" &&
  cp "$MODDIR/$xml" "$stage/perms/$xml" &&
  mknod "$stage/apps/$stock" c 0 0 || bad payload
chown -R 0:0 "$stage/apps" "$stage/perms" &&
  chmod 0755 "$stage/apps" "$stage/apps/$name" "$stage/perms" &&
  chmod 0644 "$stage/apps/$name/$name.apk" "$stage/perms/$xml" &&
  chcon u:object_r:system_file:s0 "$stage/apps" "$stage/apps/$name" "$stage/apps/$name/$name.apk" \
    "$stage/perms" "$stage/perms/$xml" || bad label
sha "$stage/apps/$name/$name.apk" @APK_SHA@ && sha "$stage/perms/$xml" @XML_SHA@ || bad payload
mount -t tmpfs -o remount,ro,nodev,nosuid modavd-installer "$stage" || bad stage

mount -t overlay -o "ro,nodev,nosuid,lowerdir=$stage/perms:$perms" overlay "$perms" || bad mount-permissions
perms_on=1
mount -t overlay -o "ro,nodev,nosuid,lowerdir=$stage/apps:$apps" overlay "$apps" || bad mount-apps
apps_on=1
for info in /proc/self/mountinfo /proc/1/mountinfo; do
  own_overlay "$perms" perms "$info" && own_overlay "$apps" apps "$info" || bad mount-check
done
for view in "" /proc/1/root; do
  sha "$view$apps/$name/$name.apk" @APK_SHA@ && sha "$view$perms/$xml" @XML_SHA@ &&
    [ ! -e "$view$apps/$stock" ] && [ -e "$view$apps/Shell" ] && [ -f "$view$perms/platform.xml" ] || bad mount-check
done

# Android starts system_server again and again when it cannot live with the new
# installer. Give the stock one back during the same boot then, and remember a
# boot that hangs for the next one.
#
# It does the same over a permission state it cannot read. The ModAVD module
# repairs that, which can take until the fifth start (kernelsu_next_state.sh),
# so the count begins again after each such failure.
watch_boot() {
  n=0 base=0 line=
  while [ "$n" -lt 90 ]; do
    sleep 1
    n=$((n + 1))
    [ "$(getprop sys.boot_completed)" != 1 ] || return
    starts=$(getprop sys.system_server.start_count)
    [ "${starts:-0}" -ge "$((base + 3))" ] || continue
    last=$line
    line=$(logcat -d -b main,system -s AccessPersistence:E | grep 'Failed to read .*access\.abx\.reservecopy' | tail -n 1)
    if [ "$line" != "$last" ]; then
      base=$((starts - 1))
      continue
    fi
    [ "$(getprop sys.boot_completed)" != 1 ] || return
    touch "$starting/failed"
    save "$starting"
    if umount "$apps" || umount -l "$apps"; then
      # The start under way may have read the folder before that, and would come
      # up with an installer whose file is gone. Begin a new one.
      setprop ctl.restart zygote
      say failed crash-loop
    else
      say failed crash-loop views-left
    fi
    return
  done
  # Held up by the permission state: not InstallerX's doing either.
  [ -z "$line" ] || return
  touch "$starting/failed"
  save "$starting"
}
selected=1
say selected
watch_boot < /dev/null > /dev/null 2>&1 &
exit 0
