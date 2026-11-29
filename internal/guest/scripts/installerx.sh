#!/system/bin/sh
# ModAVD: replace the stock PackageInstaller with InstallerX-Revived in the instance's writable system overlay
# (ModAVD/ModAVD#294), run as root by modavd (internal/emu/installerx.go):
#   sh installerx.sh install|status|postboot <dir>
# <dir> holds want.txt ("<apk_sha256> <xml_sha256>") and, for install, InstallerXRevived.apk and
# privapp-permissions.xml. Each run ends with one line "RESULT <word>":
#   install:  installed | unchanged | not-writable | bad-file | unsafe | failed
#   status:   installed | absent | outdated
#   postboot: ok | marked | absent | failed, after a line "LAUNCHER hidden" or "LAUNCHER failed <why>" when installed
# MODAVD_IX_ROOT prefixes every absolute path (tests only; unset in the guest).
R=${MODAVD_IX_ROOT:-}
ACT=$1
D=$2
PKG=com.rosan.installer.x.revived
APK_DIR=/system/priv-app/InstallerXRevived
APK_DST=$APK_DIR/InstallerXRevived.apk
XML_DIR=/system/etc/permissions
XML_DST=$XML_DIR/privapp-permissions-com.rosan.installer.x.revived.xml
NOTIFIED_MARKER=/data/local/tmp/modavd-installerx.notified
OVERLAY_NAME=ModAVDInstallerX
OVERLAY_ID="com.android.shell:$OVERLAY_NAME"
OVERLAY_RES=com.android.settings:string/config_package_installer_package_name
# The only component with MAIN / LAUNCHER: its desktop (launcher) icon. Installing goes through InstallerActivity,
# UninstallerActivity and InstallerService, which keep their own intent filters and stay enabled.
LAUNCHER_ALIAS=com.rosan.installer.ui.activity.LauncherAlias
# Keep the stock backup outside $D (/data/local/tmp/modavd-installerx) so a host-side timeout cleanup of $D cannot
# delete a backup while this script is still rolling back.
BACKUP_DIR="$R/data/local/tmp/modavd-installerx-backup"
BACKED_UP=""

result() { echo "RESULT $1"; exit "${2:-0}"; }
sum() { sha256sum "$1" 2>/dev/null | cut -d' ' -f1; }

dir_has_apk() {
  for f in "$1"/*.apk; do
    [ -f "$f" ] && return 0
  done
  return 1
}

native_present() {
  dir_has_apk "$R/system/priv-app/GooglePackageInstaller" || dir_has_apk "$R/system/priv-app/PackageInstaller"
}

count_installer_apks() {
  n=0
  for d in "$R/system/priv-app/GooglePackageInstaller" "$R/system/priv-app/PackageInstaller" "$R$APK_DIR"; do
    for f in "$d"/*.apk; do
      [ -f "$f" ] && n=$((n + 1))
    done
  done
  echo "$n"
}

read_want() {
  [ -f "$D/want.txt" ] || { echo "no $D/want.txt"; result failed 1; }
  read -r WANT_APK WANT_XML < "$D/want.txt"
  [ -n "$WANT_APK" ] && [ -n "$WANT_XML" ] || { echo "bad $D/want.txt"; result failed 1; }
}

check_state() {
  GOT_APK=$(sum "$R$APK_DST")
  GOT_XML=$(sum "$R$XML_DST")
  if [ "$GOT_APK" = "$WANT_APK" ] && [ "$GOT_XML" = "$WANT_XML" ] && ! native_present; then
    STATE=installed
  elif [ -z "$GOT_APK" ] && [ -z "$GOT_XML" ]; then
    STATE=absent
  else
    STATE=outdated
  fi
}

stage_copy() {
  src=$1
  dst=$2
  want=$3
  tmp="$dst.new"
  rm -f "$tmp" 2>/dev/null
  cp "$src" "$tmp" || return 1
  chown 0:0 "$tmp" || return 1
  chmod 644 "$tmp" || return 1
  chcon u:object_r:system_file:s0 "$tmp" || return 1
  got=$(sum "$tmp")
  [ "$got" = "$want" ] || { echo "copy hash mismatch for $dst: $got != $want"; rm -f "$tmp"; return 1; }
  return 0
}

# Back up any stock PackageInstaller directory containing an APK into $BACKUP_DIR (under /data/local/tmp, outside
# /system so Android never scans it) and record each APK's SHA-256 before modifying /system/priv-app.
backup_stock() {
  rm -rf "$BACKUP_DIR" 2>/dev/null
  mkdir -p "$BACKUP_DIR" || return 1
  BACKED_UP=""
  for name in GooglePackageInstaller PackageInstaller; do
    src="$R/system/priv-app/$name"
    [ -d "$src" ] && dir_has_apk "$src" || continue
    cp -rp "$src" "$BACKUP_DIR/$name" || return 1
    sums="$BACKUP_DIR/$name.sums"
    : > "$sums" || return 1
    for apk in "$src"/*.apk; do
      [ -f "$apk" ] || continue
      base=${apk##*/}
      want_s=$(sum "$apk")
      got_s=$(sum "$BACKUP_DIR/$name/$base")
      [ -n "$want_s" ] && [ "$got_s" = "$want_s" ] || return 1
      echo "$want_s $base" >> "$sums" || return 1
    done
    BACKED_UP="$BACKED_UP $name"
  done
  return 0
}

# Restore only missing or hash-mismatched files from $src into $dst. Files (including .apk) are restored before
# subdirectories (like oat/), and recursive calls run in a subshell so POSIX sh globals (src/dst/item/base) are not
# clobbered.
restore_dir() {
  src=$1
  dst=$2
  if [ ! -d "$dst" ]; then
    mkdir -p "$dst" || return 1
    chown 0:0 "$dst" || return 1
    chmod 755 "$dst" || return 1
    chcon u:object_r:system_file:s0 "$dst" || return 1
  fi
  for item in "$src"/*; do
    [ -f "$item" ] || continue
    base=${item##*/}
    if [ -f "$dst/$base" ] && [ "$(sum "$dst/$base")" = "$(sum "$item")" ]; then
      continue
    fi
    cp "$item" "$dst/$base.restore" || return 1
    chown 0:0 "$dst/$base.restore" || return 1
    chmod 644 "$dst/$base.restore" || return 1
    chcon u:object_r:system_file:s0 "$dst/$base.restore" || return 1
    mv "$dst/$base.restore" "$dst/$base" || { rm -f "$dst/$base.restore" 2>/dev/null; return 1; }
  done
  for item in "$src"/*; do
    [ -d "$item" ] || continue
    base=${item##*/}
    ( restore_dir "$item" "$dst/$base" ) || return 1
  done
  return 0
}

verify_stock_backup() {
  [ -n "$BACKED_UP" ] || return 1
  for name in $BACKED_UP; do
    sums="$BACKUP_DIR/$name.sums"
    [ -s "$sums" ] || return 1
    while read -r want_s base; do
      [ -n "$want_s" ] && [ -n "$base" ] || continue
      [ "$(sum "$R/system/priv-app/$name/$base")" = "$want_s" ] || return 1
    done < "$sums"
  done
  return 0
}

# Best-effort restore of backed-up stock installer(s); whether to remove InstallerXRevived depends strictly on whether
# every backed-up stock APK is verified intact on disk (verify_stock_backup), never on auxiliary files like oat/.
rollback_to_stock() {
  [ -n "$BACKED_UP" ] || return 1
  for name in $BACKED_UP; do
    ( restore_dir "$BACKUP_DIR/$name" "$R/system/priv-app/$name" ) || true
  done
  if verify_stock_backup; then
    if ! rm -rf "$R$APK_DIR" "$R$XML_DST" || [ -e "$R$APK_DST" ]; then
      echo "rollback remove InstallerX failed"
      return 1
    fi
    sync
    return 0
  fi
  return 1
}

fail_after_write() {
  rollback_to_stock || true
  rm -rf "$BACKUP_DIR" 2>/dev/null
  sync
  cnt=$(count_installer_apks)
  if [ "$cnt" -ne 1 ]; then
    echo "unsafe installer apk count after rollback: $cnt"
    result unsafe 1
  fi
  result failed 1
}

case "$ACT" in
status)
  read_want
  check_state
  result "$STATE" 0
  ;;
install)
  read_want
  SRC_APK="$D/InstallerXRevived.apk"
  SRC_XML="$D/privapp-permissions.xml"
  [ "$(sum "$SRC_APK")" = "$WANT_APK" ] || { echo "bad staged apk"; result bad-file 1; }
  [ "$(sum "$SRC_XML")" = "$WANT_XML" ] || { echo "bad staged xml"; result bad-file 1; }
  check_state
  if [ "$STATE" = installed ]; then
    result unchanged 0
  fi
  PRE_HAD_IX=0
  if [ -e "$R$APK_DST" ] || [ -e "$R$XML_DST" ]; then
    PRE_HAD_IX=1
  fi
  remount >/dev/null 2>&1
  if ! touch "$R/system/.modavd-w" 2>/dev/null; then
    echo "/system is not writable"
    result not-writable 3
  fi
  rm -f "$R/system/.modavd-w"
  if ! backup_stock; then
    rm -rf "$BACKUP_DIR" 2>/dev/null
    echo "backup stock installer failed"
    result failed 1
  fi
  if [ ! -d "$R$APK_DIR" ]; then
    mkdir -p "$R$APK_DIR" || { rm -rf "$BACKUP_DIR" 2>/dev/null; echo "mkdir $APK_DIR failed"; result failed 1; }
    chown 0:0 "$R$APK_DIR" || { rm -rf "$BACKUP_DIR" 2>/dev/null; echo "chown $APK_DIR failed"; result failed 1; }
    chmod 755 "$R$APK_DIR" || { rm -rf "$BACKUP_DIR" 2>/dev/null; echo "chmod $APK_DIR failed"; result failed 1; }
    chcon u:object_r:system_file:s0 "$R$APK_DIR" || { rm -rf "$BACKUP_DIR" 2>/dev/null; echo "chcon $APK_DIR failed"; result failed 1; }
  fi
  if [ ! -d "$R$XML_DIR" ]; then
    mkdir -p "$R$XML_DIR" || { rm -rf "$BACKUP_DIR" 2>/dev/null; echo "mkdir $XML_DIR failed"; result failed 1; }
    chown 0:0 "$R$XML_DIR" || { rm -rf "$BACKUP_DIR" 2>/dev/null; echo "chown $XML_DIR failed"; result failed 1; }
    chmod 755 "$R$XML_DIR" || { rm -rf "$BACKUP_DIR" 2>/dev/null; echo "chmod $XML_DIR failed"; result failed 1; }
    chcon u:object_r:system_file:s0 "$R$XML_DIR" || { rm -rf "$BACKUP_DIR" 2>/dev/null; echo "chcon $XML_DIR failed"; result failed 1; }
  fi
  if ! stage_copy "$SRC_APK" "$R$APK_DST" "$WANT_APK"; then
    rm -f "$R$APK_DST.new" 2>/dev/null
    [ "$PRE_HAD_IX" = 0 ] && rmdir "$R$APK_DIR" 2>/dev/null
    rm -rf "$BACKUP_DIR" 2>/dev/null
    result failed 1
  fi
  if ! stage_copy "$SRC_XML" "$R$XML_DST" "$WANT_XML"; then
    rm -f "$R$APK_DST.new" "$R$XML_DST.new" 2>/dev/null
    [ "$PRE_HAD_IX" = 0 ] && rmdir "$R$APK_DIR" 2>/dev/null
    rm -rf "$BACKUP_DIR" 2>/dev/null
    result failed 1
  fi
  if ! mv "$R$XML_DST.new" "$R$XML_DST" || ! mv "$R$APK_DST.new" "$R$APK_DST"; then
    rm -f "$R$APK_DST.new" "$R$XML_DST.new" 2>/dev/null
    echo "atomic rename failed"
    fail_after_write
  fi
  # Only remove stock installers after both new files are verified and synced so a partial failure never leaves zero installers.
  if [ "$(sum "$R$APK_DST")" != "$WANT_APK" ] || [ "$(sum "$R$XML_DST")" != "$WANT_XML" ]; then
    echo "post-move hash check failed"
    fail_after_write
  fi
  sync
  if ! rm -rf "$R/system/priv-app/GooglePackageInstaller" "$R/system/priv-app/PackageInstaller" || native_present; then
    echo "remove stock installer failed"
    fail_after_write
  fi
  rm -rf "$BACKUP_DIR" 2>/dev/null
  sync
  result installed 0
  ;;
postboot)
  p=$(pm path "$PKG" 2>/dev/null | tr -d '\r' | head -1)
  [ "$p" = "package:$APK_DST" ] || result absent 0
  # Protect InstallerX from being disabled in Android Settings (disabling the sole system installer causes
  # PackageManagerService.getRequiredInstallerLPr to crash system_server on the next cold boot). Shell-fabricated
  # overlays do not persist across reboot, so apply this idempotently on every boot.
  cur=$(cmd overlay lookup com.android.settings "$OVERLAY_RES" 2>/dev/null | tr -d '\r' | head -1)
  if [ "$cur" != "$PKG" ]; then
    cmd overlay fabricate --target com.android.settings --name "$OVERLAY_NAME" "$OVERLAY_RES" string "$PKG" >/dev/null 2>&1 || true
    cmd overlay enable "$OVERLAY_ID" >/dev/null 2>&1 || true
  fi
  # No desktop icon (ModAVD/ModAVD#331): only the launcher alias is disabled, never the package. The state
  # is kept in package-restrictions.xml across reboots; set again on every boot (a no-op when already disabled), since
  # InstallerX's own "show launcher icon" switch can turn it back on. A failure is only reported, the boot goes on.
  hide=$(pm disable --user 0 "$PKG/$LAUNCHER_ALIAS" 2>&1 | tr -d '\r')
  case "$hide" in
  *"new state: disabled"*) echo "LAUNCHER hidden" ;;
  *) echo "LAUNCHER failed $(echo "$hide" | head -1)" ;;
  esac
  if [ -e "$R$NOTIFIED_MARKER" ]; then
    result marked 0
  fi
  pm grant "$PKG" android.permission.POST_NOTIFICATIONS >/dev/null 2>&1 || result failed 1
  mkdir -p "$R/data/local/tmp" 2>/dev/null
  touch "$R$NOTIFIED_MARKER" 2>/dev/null && sync
  result ok 0
  ;;
*)
  echo "unknown action: $ACT"
  result failed 1
  ;;
esac
