#!/system/bin/sh
# API 37 only. The manager runs this as root, and handles every cold boot.
# install: installed | not-writable | bad-file | failed | partial
# status: installed | absent | partial
# uninstall: reboot (run again after a cold boot) | gone | not-writable | failed
# MODAVD_PS_ROOT redirects guest paths to a temporary tree for tests.
R=${MODAVD_PS_ROOT:-}
D=$2
PKG=com.android.vending
STUB=/product/app/LicenseChecker
APK=/product/priv-app/Phonesky/Phonesky.apk
CERT=/product/etc/security/fsverity/play_store_fsi_cert.der
XML=/product/etc/permissions/privapp-permissions-modavd-phonesky.xml
U=$R/mnt/scratch/overlay/product/upper
result() { echo "RESULT $1"; exit "${2:-0}"; }
sum() { sha256sum "$1" 2>/dev/null | cut -d' ' -f1; }
upper() { echo "$U/${1#/product/}"; }

# Never use an arbitrary path from the push directory for a root operation.
{
  read -r apk a ah && read -r cert c ch &&
  [ "$apk" = Phonesky.apk ] && [ "$a" = "$APK" ] && [ -n "$ah" ] &&
  [ "$cert" = play_store_fsi_cert.der ] && [ "$c" = "$CERT" ] && [ -n "$ch" ]
} < "$D/files.txt" || result bad-file 4

# Privileged grants must be on the APK's partition. Track this file just
# like the two pinned files for verification, rollback and removal.
cat > "$D/permissions.xml" <<'EOF' || result failed 1
<?xml version="1.0" encoding="utf-8"?>
<permissions>
    <privapp-permissions package="com.android.vending">
        <permission name="android.permission.ALLOCATE_AGGRESSIVE" />
        <permission name="android.permission.BACKUP" />
        <permission name="android.permission.BATTERY_STATS" />
        <permission name="android.permission.CHANGE_COMPONENT_ENABLED_STATE" />
        <permission name="android.permission.CHANGE_DEVICE_IDLE_TEMP_WHITELIST" />
        <permission name="android.permission.CLEAR_APP_CACHE" />
        <permission name="android.permission.DELETE_PACKAGES" />
        <permission name="android.permission.DUMP" />
        <permission name="android.permission.GET_APP_OPS_STATS" />
        <permission name="android.permission.INSTALL_PACKAGES" />
        <permission name="android.permission.INTERACT_ACROSS_USERS" />
        <permission name="android.permission.MANAGE_USERS" />
        <permission name="android.permission.PACKAGE_USAGE_STATS" />
        <permission name="android.permission.READ_PRIVILEGED_PHONE_STATE" />
        <permission name="android.permission.REAL_GET_TASKS" />
        <permission name="android.permission.SET_PREFERRED_APPLICATIONS" />
        <permission name="android.permission.UPDATE_DEVICE_STATS" />
        <permission name="android.permission.WRITE_SECURE_SETTINGS" />
    </privapp-permissions>
</permissions>
EOF
xh=$(sum "$D/permissions.xml")
[ -n "$xh" ] || result failed 1
LIST=$D/targets
printf '%s %s %s\n' "$apk" "$APK" "$ah" "$cert" "$CERT" "$ch" permissions.xml "$XML" "$xh" > "$LIST" || result failed 1

writable() {
  # remount may only disable verity this time. Never use remount -R.
  remount 2>&1 || result not-writable 3
  # A directly writable ext4 would destroy the stub. Require the actual
  # product overlay and the same upper directory we can undo at uninstall.
  if ! grep -Eq ' /product overlay [^ ]*upperdir=/mnt/scratch/overlay/product/upper(,| )' "$R/proc/mounts" ||
     [ ! -d "$U" ] || ! touch "$R/product/.modavd-w"; then
    echo "no writable product overlay"
    result not-writable 3
  fi
  rm -f "$R/product/.modavd-w"
}

state() {
  ok=0; left=0
  while read -r name target want; do
    got=$(sum "$R$target")
    if [ "$got" = "$want" ]; then echo "play $target"; ok=$((ok+1))
    elif [ -n "$got" ]; then echo "image $target"
    else echo "absent $target"; fi
    if [ -e "$R$target.new" ]; then echo "staged $target.new"; left=1; fi
  done < "$LIST"
  p=$(pm path "$PKG" 2>/dev/null | head -1)
  echo "package ${p#package:}"
  STATE=partial
  if [ -e "$R$STUB" ]; then
    echo "stub present"
    if [ "$left" = 0 ] && [ ! -e "$R$APK" ] && [ ! -e "$R$XML" ] && [ ! -e "$(upper "$CERT")" ]; then
      case "$p" in "package:$STUB/"*) STATE=absent ;; esac
    fi
  else
    echo "stub hidden"
    # PackageManager still knows the stub until the install's cold boot.
    if [ "$left" = 0 ] && [ "$ok" = 3 ]; then
      case "$1:$p" in install:*|status:package:"$APK"|status:package:/data/app/*) STATE=installed ;; esac
    fi
  fi
}

mkdirs() {
  [ -d "$1" ] && return 0
  [ -n "$1" ] && mkdirs "${1%/*}" || return 1
  mkdir "$1" || return 1
  dirs="$1 $dirs"
  chmod 755 "$1" && chcon u:object_r:system_file:s0 "$1"
}

undo() {
  left=0; boot=0
  for target in "$APK" "$CERT" "$XML"; do
    rm -f "$R$target.new" || left=1
  done
  for target in $moved; do
    case " $replaced " in
      *" $target "*) rm -f "$(upper "$target")" || left=1; boot=1 ;;
      *) rm -f "$R$target" || left=1 ;;
    esac
  done
  for d in $dirs; do rmdir "$d" 2>/dev/null; done
  if [ "$hid" = 1 ]; then
    rm -rf "$(upper "$STUB")" || left=1
    boot=1
  fi
  sync
  [ "$boot" = 1 ] && echo "undone from the next boot"
  echo "install failed: $1"
  [ "$left" = 0 ] && result failed 1
  result partial 1
}

case "$1" in
install)
  while read -r name target want; do
    [ "$(sum "$D/$name")" = "$want" ] || { echo "bad sha256: $name"; result bad-file 4; }
  done < "$LIST"
  writable
  dirs=; staged=; moved=; replaced=; hid=0
  while read -r name target want; do
    t=$R$target
    rm -f "$t.new" || undo "cannot clear $target.new"
    if [ "$(sum "$t")" = "$want" ]; then echo "kept $target"; continue; fi
    mkdirs "${t%/*}" || undo "cannot make ${target%/*}"
    cp "$D/$name" "$t.new" && chown root:root "$t.new" && chmod 644 "$t.new" &&
      chcon u:object_r:system_file:s0 "$t.new" || undo "cannot copy $target"
    staged="$staged $target"
  done < "$LIST"
  for target in $staged; do
    t=$R$target
    if [ -e "$t" ]; then replaced="$replaced $target"; fi
    mv "$t.new" "$t" || undo "cannot move $target"
    moved="$moved $target"
    echo "copied $target"
  done
  if [ -e "$R$STUB" ]; then
    hid=1
    rm -rf "$R$STUB" || undo "cannot hide $STUB"
  fi
  pm enable "$PKG" >/dev/null 2>&1
  sync
  state install
  [ "$STATE" = installed ] || undo "incomplete after copying"
  result installed
  ;;
status)
  state status
  result "$STATE"
  ;;
uninstall)
  # Check the mounted overlay before declaring success. Otherwise a boot
  # without scratch could look like a successful restore of the stub.
  writable
  state status
  if [ "$STATE" = absent ]; then
    pm enable "$PKG" >/dev/null 2>&1 || result failed 1
    result gone
  fi
  am force-stop "$PKG" >/dev/null 2>&1
  pm disable "$PKG" >/dev/null 2>&1
  case "$(pm uninstall-system-updates "$PKG" 2>&1)" in
    *Success*) echo "removed updates of $PKG" ;;
  esac
  case "$(pm path "$PKG" 2>/dev/null | head -1)" in
    package:/data/app/*) echo "store update still installed"; result failed 1 ;;
  esac
  for target in "$APK" "$CERT" "$XML"; do
    f=$(upper "$target")
    rm -f "$f" "$f.new" || result failed 1
  done
  rmdir "$U/priv-app/Phonesky" 2>/dev/null
  rm -rf "$(upper "$STUB")" || result failed 1
  sync
  result reboot
  ;;
*) result failed 2 ;;
esac
