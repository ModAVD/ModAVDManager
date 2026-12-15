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
APEX=/product/apex/com.google.android.gmssystem.prodvic.apex
GSF=/system_ext/priv-app/GoogleServicesFramework/GoogleServicesFramework.apk
CERT=/product/etc/security/fsverity/play_store_fsi_cert.der
XML=/product/etc/permissions/privapp-permissions-modavd-phonesky.xml
OVERLAY=$R/mnt/scratch/overlay
result() { echo "RESULT $1"; exit "${2:-0}"; }
sum() { sha256sum "$1" 2>/dev/null | cut -d' ' -f1; }
upper() {
  path=${1#/}
  echo "$OVERLAY/${path%%/*}/upper/${path#*/}"
}

# Never use an arbitrary path from the push directory for a root operation.
{
  read -r apk a ah && read -r apex b bh && read -r gsf g gh && read -r cert c ch &&
  ! read -r extra && [ -z "$extra" ] &&
  [ "$apk" = Phonesky.apk ] && [ "$a" = "$APK" ] && [ -n "$ah" ] &&
  [ "$apex" = com.google.android.gmssystem.prodvic.apex ] && [ "$b" = "$APEX" ] && [ -n "$bh" ] &&
  [ "$gsf" = GoogleServicesFramework.apk ] && [ "$g" = "$GSF" ] && [ -n "$gh" ] &&
  [ "$cert" = play_store_fsi_cert.der ] && [ "$c" = "$CERT" ] && [ -n "$ch" ]
} < "$D/files.txt" || result bad-file 4

# Privileged grants must be on the APK's partition. Track this file just
# like the four pinned files. Both API 37 images grant GSF the same
# permissions in system_ext. Play services carries its own in the APEX.
cat > "$D/permissions.xml" <<'EOF' || result failed 1
<?xml version="1.0" encoding="utf-8"?>
<permissions>
    <privapp-permissions package="com.android.vending">
        <permission name="android.permission.ALLOCATE_AGGRESSIVE"/>
        <permission name="android.permission.BACKUP"/>
        <permission name="android.permission.BATTERY_STATS"/>
        <permission name="android.permission.CHANGE_COMPONENT_ENABLED_STATE"/>
        <permission name="android.permission.CHANGE_DEVICE_IDLE_TEMP_WHITELIST"/>
        <permission name="android.permission.CHANGE_OVERLAY_PACKAGES"/>
        <permission name="android.permission.CLEAR_APP_CACHE"/>
        <permission name="android.permission.CONNECTIVITY_INTERNAL"/>
        <permission name="android.permission.DELETE_PACKAGES"/>
        <permission name="android.permission.DUMP"/>
        <permission name="android.permission.FORCE_STOP_PACKAGES"/>
        <permission name="android.permission.GET_ACCOUNTS_PRIVILEGED"/>
        <permission name="android.permission.GET_APP_OPS_STATS"/>
        <permission name="android.permission.HIDE_STATUS_BAR_NOTIFICATION"/>
        <permission name="android.permission.INSTALL_PACKAGES"/>
        <permission name="android.permission.INTERACT_ACROSS_USERS"/>
        <permission name="android.permission.LOADER_USAGE_STATS"/>
        <permission name="android.permission.MANAGE_CLOUDSEARCH"/>
        <permission name="android.permission.MANAGE_ROLLBACKS"/>
        <permission name="android.permission.MANAGE_USERS"/>
        <permission name="android.permission.PACKAGE_USAGE_STATS"/>
        <permission name="android.permission.PACKAGE_VERIFICATION_AGENT"/>
        <permission name="android.permission.QUERY_ADVANCED_PROTECTION_MODE"/>
        <permission name="android.permission.READ_SYSTEM_GRAMMATICAL_GENDER"/>
        <permission name="android.permission.READ_PRIVILEGED_PHONE_STATE"/>
        <permission name="android.permission.READ_RUNTIME_PROFILES"/>
        <permission name="android.permission.REAL_GET_TASKS"/>
        <permission name="android.permission.REBOOT"/>
        <permission name="android.permission.SEND_DEVICE_CUSTOMIZATION_READY"/>
        <permission name="android.permission.SEND_SAFETY_CENTER_UPDATE"/>
        <permission name="android.permission.SEND_SMS_NO_CONFIRMATION"/>
        <permission name="android.permission.SET_PREFERRED_APPLICATIONS"/>
        <permission name="android.permission.START_ACTIVITIES_FROM_BACKGROUND"/>
        <permission name="android.permission.STATUS_BAR"/>
        <permission name="android.permission.SUBSTITUTE_NOTIFICATION_APP_NAME"/>
        <permission name="android.permission.UPDATE_DEVICE_STATS"/>
        <permission name="android.permission.WRITE_SECURE_SETTINGS"/>
        <permission name="com.android.permission.USE_INSTALLER_V2"/>
        <permission name="android.permission.OVERRIDE_COMPAT_CHANGE_CONFIG_ON_RELEASE_BUILD"/>
        <permission name="com.google.android.settings.setup.dock.RUN_DOCK_SETUP"/>
    </privapp-permissions>
</permissions>
EOF
xh=$(sum "$D/permissions.xml")
[ -n "$xh" ] || result failed 1
LIST=$D/targets
printf '%s %s %s\n' "$apk" "$APK" "$ah" "$apex" "$APEX" "$bh" \
  "$gsf" "$GSF" "$gh" "$cert" "$CERT" "$ch" permissions.xml "$XML" "$xh" > "$LIST" || result failed 1

writable() {
  # remount may only disable verity this time. Never use remount -R.
  remount 2>&1 || result not-writable 3
  # Both partitions must have undoable overlays before either is changed.
  for part in product system_ext; do
    if ! grep -Eq " /$part overlay [^ ]*upperdir=/mnt/scratch/overlay/$part/upper(,| )" "$R/proc/mounts" ||
       [ ! -d "$OVERLAY/$part/upper" ] || ! touch "$R/$part/.modavd-w"; then
      echo "no writable $part overlay"
      result not-writable 3
    fi
    rm -f "$R/$part/.modavd-w"
  done
}

state() {
  complete=1; left=0; overlaid=0
  while read -r name target want; do
    got=$(sum "$R$target")
    if [ "$got" = "$want" ]; then
      echo "play $target"
    else
      complete=0
      if [ -n "$got" ]; then echo "image $target"; else echo "absent $target"; fi
    fi
    if [ -e "$(upper "$target")" ]; then overlaid=1; fi
    if [ -e "$R$target.new" ]; then echo "staged $target.new"; left=1; fi
  done < "$LIST"
  p=$(pm path "$PKG" 2>/dev/null | head -1)
  echo "package ${p#package:}"
  STATE=partial
  if [ -e "$R$STUB" ]; then
    echo "stub present"
    if [ "$left" = 0 ] && [ ! -e "$R$APK" ] && [ ! -e "$R$XML" ] && [ "$overlaid" = 0 ]; then
      case "$p" in "package:$STUB/"*) STATE=absent ;; esac
    fi
  else
    echo "stub hidden"
    # PackageManager still knows the stub until the install's cold boot.
    if [ "$left" = 0 ] && [ "$complete" = 1 ]; then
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
  while read -r name target want; do
    rm -f "$R$target.new" || left=1
  done < "$LIST"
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
  while read -r name target want; do
    f=$(upper "$target")
    rm -f "$f" "$f.new" || result failed 1
  done < "$LIST"
  rmdir "$OVERLAY/product/upper/priv-app/Phonesky" 2>/dev/null
  rm -rf "$(upper "$STUB")" || result failed 1
  sync
  result reboot
  ;;
*) result failed 2 ;;
esac
