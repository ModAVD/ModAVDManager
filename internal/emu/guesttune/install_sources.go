package guesttune

// AllowInstallSourcesScript lets every app that asks for REQUEST_INSTALL_PACKAGES install APKs while that app op is
// still in its default mode (`android` itself excluded), printing each package allowed this time along with its prior
// state (`<package>(unset)` or `<package>(default)`). Modes set otherwise (toggled by the user, set on the UID, or
// allowed at an earlier boot) are left alone; an app whose mode cannot be read or parsed is not written and counts as
// failed. Enumeration prefers `dumpsys package perm`'s `AppOp Permissions` index (Android 17 omitted `requested
// permissions:` from bulk `dumpsys package packages`) and falls back to `dumpsys package packages` when `AppOp
// Permissions:` is absent. Enumeration failure exits 2; a failed app prints "failed: <package>", the rest go on, and
// the exit code is 1. dumpsys also exits 0 when the service is missing, so finding neither permission nor package
// headers counts as an enumeration failure.
//
// After a change the modes are written to /data/system/appops.xml at once (`appops write-settings`, a failure prints
// "write-settings failed" and exits 1): system_server only writes them about 30 minutes later, and the guest Vulkan
// fix (step 11) restarts system_server seconds after this step, so a new instance never kept them and the system
// installer, finding the mode back at default, set it to deny on the first APK install (11-15).
const AllowInstallSourcesScript = `set -o pipefail; ` +
	`list=$(dumpsys package perm 2>/dev/null` +
	` | awk '/^Permissions:/ || /^  Permission \[/ { ok = 1 }` +
	` /^AppOp Permissions:/ { appop = 1 }` +
	` /^  AppOp Permission android\.permission\.REQUEST_INSTALL_PACKAGES:/ { req = 1; appop = 1; next }` +
	` req && /^    [^ ]/ { if ($1 != "" && $1 != "android") print $1; next }` +
	` req { req = 0 }` +
	` END { if (!ok && !appop) exit 3; if (!appop) exit 4 }'` +
	` | sort -u); rc=$?; ` +
	`if [ $rc = 4 ]; then` +
	` list=$(dumpsys package packages 2>/dev/null` +
	` | awk '/^  Package \[/ { n++; p = substr($2, 2, length($2) - 2) }` +
	` /android\.permission\.REQUEST_INSTALL_PACKAGES/ { if (p != "" && p != "android") print p }` +
	` END { if (n == 0) exit 3 }'` +
	` | sort -u); rc=$?;` +
	` fi; ` +
	`if [ $rc != 0 ]; then echo "dumpsys package failed"; exit 2; fi; ` +
	`fail=0; changed=0; ` +
	`for p in $list; do` +
	` m=$(appops get "$p" REQUEST_INSTALL_PACKAGES 2>&1)` +
	` || { echo "failed: $p"; fail=1; continue; };` +
	` uid_def=0;` +
	` case "$m" in` +
	` *"Uid mode: REQUEST_INSTALL_PACKAGES: default"*) uid_def=1 ;;` +
	` *"Uid mode: REQUEST_INSTALL_PACKAGES: "*) continue ;; esac;` +
	` pm=$(printf '%s\n' "$m" | grep -v '^Uid mode:' | grep -v '^Default mode:' || true);` +
	` case "$pm" in` +
	` *"REQUEST_INSTALL_PACKAGES: default"*) prev=default ;;` +
	` *"REQUEST_INSTALL_PACKAGES: "*) continue ;;` +
	` *"No operations."*) prev=unset ;;` +
	` *) if [ $uid_def = 1 ] && [ -z "$pm" ]; then prev=default; else echo "failed: $p"; fail=1; continue; fi ;; esac;` +
	` if appops set "$p" REQUEST_INSTALL_PACKAGES allow; then echo "$p($prev)"; changed=1;` +
	` else echo "failed: $p"; fail=1; fi;` +
	` done; ` +
	`if [ $changed = 1 ] && ! appops write-settings >/dev/null 2>&1; then echo "write-settings failed"; fail=1; fi; ` +
	`exit $fail`
