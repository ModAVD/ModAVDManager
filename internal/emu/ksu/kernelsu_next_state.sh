
# Android writes the permission state and its reserve copy from the same memory.
# When that write is bad, neither file can be read: system_server dies on every
# start, adbd is restarted with it, and the host cannot reach the guest at all.
# Repair it here, with the copy that the last complete boot has read (ModAVD/ModAVD#990).
state_dir=/data/adb/modavd-state
access=/data/misc_de/0/apexdata/com.android.permission/access.abx
appops=/data/system/appops_accesses.xml

# The console is quiet once Android is up, so leave the note in logcat as well.
state_note() {
  echo "<4>modavd: $1" > /dev/kmsg
  log -p w -t modavd "$1"
}

# One record with an impossible number makes AppOps throw each time it saves
# this file: 30 minutes into every run and at every shutdown. So the file is
# never written again. It only says when apps last used a permission.
drop_bad_appops() {
  [ -f "$appops" ] || return 0
  for f in $(find /data/system/dropbox -name 'system_server_crash@*' -newer "$appops" 2>/dev/null); do
    case "$f" in *.gz) zcat "$f" ;; *) cat "$f" ;; esac 2>/dev/null > "$state_dir/crash.txt"
    grep -q 'ArrayIndexOutOfBoundsException' "$state_dir/crash.txt" &&
      grep -q 'AppOpsService\.writeRecentAccesses' "$state_dir/crash.txt" || continue
    mv -f "$appops" "$state_dir/appops_accesses.bad" &&
      state_note "app usage records were damaged, starting new ones"
    break
  done
  rm -f "$state_dir/crash.txt"
}

# $1: the copy to put back, or nothing to let Android build the default state.
replace_access() {
  [ ! -f "$access" ] || cp -f "$access" "$state_dir/access.bad"
  rm -f "$state_dir/access.next"
  for f in "$access" "$access.reservecopy"; do
    if [ -n "$1" ]; then
      cp -f "$1" "$f.modavd" && chown 1000:1000 "$f.modavd" && chmod 0600 "$f.modavd" &&
        restorecon "$f.modavd" && mv -f "$f.modavd" "$f" || return 1
    else
      rm -f "$f"
    fi
  done
}

# Sleeps until system_server starts again, which it does not do in a normal run.
watch_state() {
  last= fixed=0 tries=0 n=$(getprop sys.system_server.start_count)
  while :; do
    /data/adb/ksu/bin/resetprop -w sys.system_server.start_count "$n" || return
    n=$(getprop sys.system_server.start_count)
    [ "$n" -gt 1 ] 2>/dev/null || continue
    drop_bad_appops
    line=$(logcat -d -b main,system -s AccessPersistence:E | grep 'Failed to read .*access\.abx\.reservecopy' | tail -n 1)
    if [ -z "$line" ] || [ "$line" = "$last" ]; then
      # The last start did read the state, so a later failure is a new one.
      tries=0
      continue
    fi
    last=$line
    # The start that was under way during the last repair may have read the old file.
    [ "$((n - 1))" -gt "$fixed" ] || continue
    tries=$((tries + 1)) fixed=$n
    if [ "$tries" = 1 ] && [ -s "$state_dir/access.good" ]; then
      replace_access "$state_dir/access.good" &&
        state_note "permission state was unreadable, restored the last good copy"
    elif [ "$tries" -le 2 ]; then
      tries=2
      replace_access "" &&
        state_note "permission state was unreadable, Android starts with default permissions"
    else
      state_note "permission state is still unreadable, giving up"
      return
    fi
  done
}

if mkdir -p "$state_dir" && chmod 0700 "$state_dir"; then
  drop_bad_appops
  # boot-completed.sh keeps this copy only if Android comes up with it.
  rm -f "$state_dir/access.next"
  if cmp -s "$access" "$access.reservecopy"; then
    cp -f "$access" "$state_dir/access.next" || rm -f "$state_dir/access.next"
  fi
  watch_state < /dev/null > /dev/null 2>&1 &
fi
