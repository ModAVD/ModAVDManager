#!/system/bin/sh
# Android came up. Nothing here waits for the manager, so it also holds after a
# reboot from inside Android.
MODDIR=${0%/*}
pkg=@PACKAGE@
starting=$MODDIR/@STARTING@
notified=@NOTIFIED@
# Without InstallerX there is nothing to do, and the marker of a boot that gave
# it up stays.
[ "$(getprop sys.boot_completed)" = 1 ] && [ -f /system/priv-app/InstallerXRevived/InstallerXRevived.apk ] || exit 0
# However long it took, this boot has finished with it.
if [ -e "$starting" ]; then
  rm -rf "$starting" && { fsync "$MODDIR" 2>/dev/null || sync; }
fi

# Settings greys out Disable for the package named here. With the only system
# installer disabled, Android would not start again. The overlay does not
# outlive a boot.
res=com.android.settings:string/config_package_installer_package_name
cmd overlay fabricate --target com.android.settings --name ModAVDInstallerX "$res" string "$pkg"
cmd overlay enable com.android.shell:ModAVDInstallerX
[ "$(cmd overlay lookup com.android.settings "$res" | tr -d '\r')" = "$pkg" ] ||
  echo "<4>modavd: installer not protected from being disabled" > /dev/kmsg

# Once for each time Android sets the app up: progress and results are
# notifications. Later the choice is the user's, also after an update of this
# module, so the note is kept outside of it.
since=$(dumpsys package "$pkg" | grep -m 1 firstInstallTime=)
if [ "$(cat "$notified" 2>/dev/null)" != "$since" ]; then
  mkdir -p "${notified%/*}" && pm grant "$pkg" android.permission.POST_NOTIFICATIONS && echo "$since" > "$notified"
fi
exit 0
