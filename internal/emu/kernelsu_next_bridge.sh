# Next Play only. A complete #464 boot request (including 0,0,0 for
# forwarding only) is required on EVERY cold boot. Never evaluate or log CSV.
bridge_list() {
  getprop "ro.boot.modavd.bridge.$1" | LC_ALL=C awk -F, '
    NR != 1 || !length($0) || length($0) > 1024 { exit 1 }
    /^0$/ { next }
    /^,|,$|,,/ { exit 1 }
    {
      for (i = 1; i <= NF; i++)
        if (length($i) > 127 || $i !~ /^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$/) exit 1
    }
    END { if (NR != 1) exit 1 }'
}

bridge_factory_entry() {
  [ "$(getprop "$entry")" = "$stock" ] || return 1
  for key in init.svc.zygote init.svc.zygote_secondary; do
    phase=$(getprop "$key") || return 1
    case "$phase" in ""|stopped) ;; *) return 1 ;; esac
  done
  phase=$(getprop sys.boot_completed) || return 1
  [ -z "$phase" ] || [ "$phase" = 0 ]
}

# r08 mounts binfmt_misc at early-init, but its stock-name rc triggers
# run AFTER zygote. Keep the two original arm64 registrations even if we
# select the shim. This is a 64-bit-only image with no ARM32 runner.
bridge_check_rules() {
  runner=/system/bin/ndk_translation_program_runner_binfmt_misc_arm64
  rules=/system/etc/binfmt_misc
  fmt=/proc/sys/fs/binfmt_misc
  second=$(getprop ro.berberis.is_2nd_native_bridge) || return 1
  case "$second" in ""|0|false) ;; *) return 1 ;; esac
  [ "$(getprop ro.system.product.cpu.abilist)" = x86_64,arm64-v8a ] &&
    [ ! -e /system/bin/ndk_translation_program_runner_binfmt_misc ] &&
    [ -x "$runner" ] && [ -w "$fmt/register" ] && [ ! -L "$fmt/register" ] &&
    grep -qx enabled "$fmt/status" &&
    awk -v p="$fmt" '$5 == p && / - binfmt_misc / { n++ } END { exit (n != 1) }' /proc/self/mountinfo &&
    bridge_digest /system/etc/init/berberis_arm_or_arm64.rc e0940fb0c3bb1c51eb805c29d98855dfe7bbef465adaa642957060c4b11cd1a6 &&
    bridge_digest "$runner" f545b08f7d7ce29597f602c427dccc006a5a86e703aa8a24188253189a6f3568 &&
    bridge_digest "$rules/arm64_exe" 8b200e96e4f2fbf8f081ce363864f8eb8f882517b206c9e33bb6803c5fb69a4a &&
    bridge_digest "$rules/arm64_dyn" 7279f4427ca4626f6fd6a8535827d94868b2882ec9963078e1b1a7a8eb20f0ca || return 1
  for f in arm64_exe arm64_dyn; do
    [ ! -e "$fmt/$f" ] && [ ! -L "$fmt/$f" ] || return 1
  done
}

# Never replace, enable, delete, or redirect an existing handler. These
# exact factory entries also belong on a stock boot, including rollback.
bridge_register_stock() {
  for f in arm64_exe arm64_dyn; do
    [ ! -e "$fmt/$f" ] && [ ! -L "$fmt/$f" ] &&
      cat "$rules/$f" > "$fmt/register" &&
      grep -qx enabled "$fmt/$f" && grep -qx "interpreter $runner" "$fmt/$f" &&
      grep -qx 'flags: P' "$fmt/$f" || return 1
  done
}

bridge_digest() {
  [ -f "$1" ] && [ ! -L "$1" ] && [ "$(sha256sum "$1" | cut -d' ' -f1)" = "$2" ]
}

bridge_lib() {
  [ "$(stat -c '%u:%g:%a:%h' "$1")" = 0:0:644:1 ] &&
    [ "$(/system/bin/ls -Zd "$1" | awk '{print $1}')" = u:object_r:system_lib_file:s0 ] &&
    bridge_digest "$1" "$2"
}

# Do not hide any mount, in particular the optional translation-table
# library. Do not mount over an existing shim name, even a dangling link.
bridge_clear_view() {
  for f in "$1$lib/$shim" "$1$lib/$gate"; do
    [ ! -e "$f" ] && [ ! -L "$f" ] || return 1
  done
  awk -v p="$lib" '$5 == p || index($5,p "/") == 1 { bad=1 }
    END { exit (!NR || bad) }' "$2"
}

# The r08 /data superblock supports casefold, which overlayfs rejects
# even for a directory without that flag. Use a fresh, bounded tmpfs.
# Refuse stacked/submounts and recheck the same mount ID after sealing.
bridge_stage_id() {
  awk -v p="$stage" -v mode="$1" '
    $5 == p {
      n++
      opts="," $6 ","
      if ($4 == "/" && $(NF-3) == "-" && $(NF-2) == "tmpfs" && $(NF-1) == "modavd-bridge" &&
          (mode == "" || (index(opts, "," mode ",") && index("," $NF ",", "," mode ",") &&
            opts ~ /,nosuid,/ && opts ~ /,nodev,/ && opts !~ /,noexec,/))) id=$1
    }
    index($5,p "/") == 1 { bad=1 }
    END { if (n != 1 || !id || bad) exit 1; print id }' /proc/self/mountinfo
}

bridge_drop_stage() {
  [ "$(bridge_stage_id "")" = "$stage_id" ] && umount "$stage" && rmdir "$stage" ||
    echo "<4>modavd: bridge stage cleanup not confirmed" > /dev/kmsg
}

bridge_stage_ok() {
  [ "$(bridge_stage_id "$1")" = "$stage_id" ] && [ ! -L "$stage" ] &&
    [ "$(stat -c '%u:%g:%a' "$stage")" = 0:0:700 ]
}

bridge_stage_pair() {
  bridge_stage_ok rw || return 1
  for f in "$shim" "$gate"; do
    [ ! -e "$stage/$f" ] && [ ! -L "$stage/$f" ] && cat "$dir/$f" > "$stage/$f" || return 1
  done
  chown 0:0 "$stage/$shim" "$stage/$gate" && chmod 0644 "$stage/$shim" "$stage/$gate" &&
    chcon u:object_r:system_lib_file:s0 "$stage/$shim" "$stage/$gate" &&
    mount -t tmpfs -o remount,ro,nodev,nosuid modavd-bridge "$stage" &&
    bridge_stage_ok ro && bridge_pair_dir "$stage" &&
    bridge_lib "$stage/$shim" "$shim_sha" && bridge_lib "$stage/$gate" "$gate_sha"
}

bridge_own_view() {
  awk -v p="$lib" -v src="lowerdir=$lib:$stage" '
    $5 == p {
      n++
      opts="," $6 ","
      if (opts ~ /,ro,/ && opts ~ /,nosuid,/ && opts ~ /,nodev,/ && opts !~ /,noexec,/ &&
          index($0, " - overlay ") && index("," $NF ",", "," src ",")) own=1
    }
    index($5,p "/") == 1 { bad=1 }
    END { exit (n != 1 || !own || bad) }' "$1"
}

bridge_visible() {
  bridge_own_view "$2" &&
    bridge_lib "$1$lib/$shim" "$shim_sha" && bridge_lib "$1$lib/$gate" "$gate_sha" &&
    bridge_digest "$1$lib/$stock" "$stock_sha"
}

start_next_bridge() (
  entry=ro.dalvik.vm.native.bridge
  shim=libmodavd_bridge.so
  gate=libmodavd_gate_next.so
  stock=libndk_translation.so
  shim_sha=@SHIM_SHA@
  gate_sha=@GATE_SHA@
  stock_sha=addd8524d98d8d2c8844a7881b05033616f3e03098bb9eb9c9c62a699e6ddd0e
  lib=/system/lib64
  dir=$MODDIR/bridge
  trial=$MODDIR/.bridge-starting
  rp=/data/adb/ksu/bin/resetprop

  [ -n "$(getprop ro.boot.modavd.bridge.games)" ] || exit 0
  bridge_list games && bridge_list nosigsegv && bridge_list chain || exit 1
  [ ! -e "$trial" ] && [ ! -L "$trial" ] && [ -x "$rp" ] || exit 1
  [ "$(getprop ro.boot.qemu)" = 1 ] || [ "$(getprop ro.kernel.qemu)" = 1 ] || exit 1
  [ "$(uname -m)" = x86_64 ] && [ "$(getenforce)" = Enforcing ] &&
    [ "$(getprop ro.system.build.id)" = CE2A.260420.051.A2 ] &&
    [ "$(getprop ro.build.version.sdk)" = 37 ] &&
    [ "$(getprop ro.berberis.version)" = 16.0.0 ] &&
    [ "$(getprop ro.berberis.flags)" = accurate-sigsegv ] &&
    [ "$(getprop ro.dalvik.vm.isa.arm64)" = x86_64 ] &&
    [ "$(getprop ro.enable.native.bridge.exec)" = 1 ] || exit 1
  bridge_factory_entry && bridge_check_rules || exit 1
  bridge_clear_view "" /proc/self/mountinfo && bridge_clear_view /proc/1/root /proc/1/mountinfo &&
    bridge_digest "$lib/$stock" "$stock_sha" || {
      echo "<4>modavd: bridge requires the unmounted r08 stock translator" > /dev/kmsg
      exit 0
    }
  [ "$MODDIR" = /data/adb/modules/modavd ] && [ ! -L "$MODDIR" ] && bridge_pair_dir "$dir" &&
    bridge_digest "$dir/$shim" "$shim_sha" && bridge_digest "$dir/$gate" "$gate_sha" || exit 1
  for f in "$dir/$shim" "$dir/$gate"; do
    [ "$(stat -c %h "$f")" = 1 ] || exit 1
  done
  stage=$(mktemp -d /dev/.modavd-bridge.XXXXXX) || exit 1
  if ! mount -t tmpfs -o nodev,nosuid,mode=0700,size=1m modavd-bridge "$stage"; then
    echo "<4>modavd: bridge tmpfs unavailable" > /dev/kmsg
    rmdir "$stage"
    exit 1
  fi
  stage_id=$(bridge_stage_id "") || {
    echo "<4>modavd: bridge tmpfs not identified" > /dev/kmsg
    exit 1
  }
  trap 'bridge_drop_stage' 0
  bridge_stage_pair || {
    echo "<4>modavd: bridge tmpfs pair not verified" > /dev/kmsg
    exit 1
  }

  # Stock stays first. No upper/work dir, system remount, policy changes
  # or persistent properties. Keep the sealed lower until rollback/reboot.
  mount -t overlay -o "ro,nodev,nosuid,lowerdir=$lib:$stage" overlay "$lib" || exit 1
  trap - 0
  if bridge_stage_ok ro && bridge_visible "" /proc/self/mountinfo &&
      bridge_visible /proc/1/root /proc/1/mountinfo &&
      bridge_factory_entry && bridge_register_stock && bridge_factory_entry && mkdir "$trial"; then
    if "$rp" -n "$entry" "$shim" && [ "$(getprop "$entry")" = "$shim" ]; then
      echo "<6>modavd: Next bridge entry selected" > /dev/kmsg
      exit 0
    fi
    # resetprop may have changed the value even on error. Never remove a
    # library that might be selected, or overwrite a foreign bridge.
    if [ "$(getprop "$entry")" = "$shim" ]; then
      "$rp" -n "$entry" "$stock" || :
    fi
    if [ "$(getprop "$entry")" != "$stock" ]; then
      echo "<3>modavd: bridge rollback unconfirmed; cold boot without bridge" > /dev/kmsg
      exit 1
    fi
    rmdir "$trial" || :
  fi
  if [ "$(getprop "$entry")" = "$stock" ] && bridge_own_view /proc/self/mountinfo; then
    if umount "$lib"; then
      bridge_drop_stage
    else
      echo "<3>modavd: bridge view rollback failed" > /dev/kmsg
    fi
  fi
  exit 1
)
start_next_bridge || echo "<4>modavd: Next bridge not confirmed" > /dev/kmsg
