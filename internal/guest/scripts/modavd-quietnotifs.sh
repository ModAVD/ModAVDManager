#!/system/bin/sh
# modavd-quietnotifs.sh - the system's own data usage and Safety Center
# notifications off; apps' notifications stay. Run as root (adb shell su 0 sh
# ...). modavd runs it once per instance (ModAVD/ModAVD#359).
#
# Why: bulk traffic goes over eth0 (mas-wifi-fastpath.sh), which Android counts
# as mobile data. A game download soon passes the default warning (2 GiB), and
# the system posts "Data warning: You've used ... of data" (pkg android, channel
# NETWORK_ALERTS) again every billing cycle; a data limit, were there one, would
# cut mobile data and send the traffic over the slow Wi-Fi. The Safety Center's
# recommendations ("Set a screen lock", channel safety_center_recommendation)
# mean nothing on an emulator either.
#
# What it does (measured 12-01 on 0.44.1, both survive a reboot):
#   - carrier config, persistent override (-p): data warning and data limit
#     -2 (DATA_CYCLE_THRESHOLD_DISABLED; -1 would be the system default) and
#     the rapid usage alert off. NetworkPolicyManager then sets the inferred
#     policy to warningBytes=-1 limitBytes=-1 at once and withdraws a data
#     warning it had posted by itself. A policy the user set in Settings
#     (inferred=false) is not touched by the system. The network stays as it
#     is (eth0 up, MOBILE and WIFI validated, nothing restricted).
#     set-value's "New value" is sometimes the old one: get-value is the check.
#   - device_config privacy safety_center_notifications_enabled false: the
#     Safety Center posts no more notifications (it keeps working otherwise).
#     A notification it has posted already stays; `cmd safety_center
#     clear-data` withdraws it (its stored issue state is rebuilt at the next
#     refresh). A failed clear-data is reported, not a failure.
#
# Prints one line per item, the last one "result: ok" (everything read back as
# set; exit 0) or "result: failed" (exit 1).
#
# MODAVD_QUIET_WAIT (seconds, default 10): how long the policy may take to follow.

WAIT=${MODAVD_QUIET_WAIT:-10}
fail=0

cc_value() {
	cmd phone cc get-value "$1" 2>/dev/null | tr -d '\r' | awk -v k="$1" '$1 == k { v = $NF } END { print v }'
}

cc_ok=1
for kv in data_warning_threshold_bytes_long=-2 data_limit_threshold_bytes_long=-2 data_rapid_notification_bool=false; do
	k=${kv%%=*}
	v=${kv#*=}
	cmd phone cc set-value -p "$k" "$v" >/dev/null 2>&1
	got=$(cc_value "$k")
	if [ "$got" = "$v" ]; then
		echo "cc: $k=$got"
	else
		echo "cc failed: $k=${got:-?} (want $v)"
		fail=1
		cc_ok=0
	fi
done

# inferred policies that still warn or limit (the user's own ones are theirs)
pending() {
	dumpsys netpolicy 2>/dev/null | tr -d '\r' | grep 'NetworkPolicy{' | grep 'inferred=true' |
		grep -v 'warningBytes=-1 limitBytes=-1'
}
if [ $cc_ok = 1 ]; then
	n=0
	left=$(pending)
	while [ -n "$left" ] && [ $n -lt "$WAIT" ]; do
		sleep 1
		n=$((n + 1))
		left=$(pending)
	done
	if [ -n "$left" ]; then
		echo "policy failed: $(echo "$left" | sed -n 's/.*\(warningBytes=[^ ]* limitBytes=[^ ]*\).*/\1/p' | head -1)"
		fail=1
	else
		echo "policy: no data warning or limit"
	fi
fi

device_config put privacy safety_center_notifications_enabled false >/dev/null 2>&1
got=$(device_config get privacy safety_center_notifications_enabled 2>/dev/null | tr -d '\r')
if [ "$got" = false ]; then
	echo "safety_center: notifications off"
	if ! cmd safety_center clear-data >/dev/null 2>&1; then
		echo "safety_center: clear-data failed (a notification shown already stays)"
	fi
else
	echo "safety_center failed: notifications_enabled=${got:-?}"
	fail=1
fi

if [ $fail = 0 ]; then
	echo "result: ok"
else
	echo "result: failed"
fi
exit $fail
