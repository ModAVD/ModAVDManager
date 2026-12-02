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
#     Measured 12-02 (headless, 0.44.1): while the default subscription does not
#     exist yet (from the phone service answering until the SIM state is
#     LOADED, 1-3 s of every boot) get-value reads the stock values and a
#     set-value is dropped without a word - not stored either, it does not show
#     up after the SIM is loaded. After LOADED a set-value is read back at once
#     for the first key, up to a second later for the next ones. So the set and
#     the read-back are one round that repeats (a second apart, up to
#     MODAVD_QUIET_CC_WAIT seconds), and a round counts only when the SIM was
#     LOADED before its first set-value.
#   - device_config privacy safety_center_notifications_enabled false: the
#     Safety Center posts no more notifications (it keeps working otherwise).
#     A notification it has posted already stays; `cmd safety_center
#     clear-data` withdraws it (its stored issue state is rebuilt at the next
#     refresh). A failed clear-data is reported, not a failure.
#
# Prints one line per item, the last one "result: ok" (everything read back as
# set; exit 0) or "result: failed" (exit 1).
#
# MODAVD_QUIET_CC_WAIT (seconds, default 12): how long the carrier config may
# take to accept the overrides after the boot.
# MODAVD_QUIET_WAIT (seconds, default 10): how long the policy may take to follow.

CC_WAIT=${MODAVD_QUIET_CC_WAIT:-12}
WAIT=${MODAVD_QUIET_WAIT:-10}
fail=0

cc_value() {
	cmd phone cc get-value "$1" 2>/dev/null | tr -d '\r' | awk -v k="$1" '$1 == k { v = $NF } END { print v }'
}

sim_loaded() {
	case $(getprop gsm.sim.state 2>/dev/null) in
	*LOADED*) return 0 ;;
	esac
	return 1
}

# One round: the SIM state first, then every key set and read back. cc_out holds the round's lines, cc_ok = 1 when
# the SIM was loaded and all three read back as set.
cc_round() {
	cc_out=
	cc_ok=1
	sim=$(getprop gsm.sim.state 2>/dev/null)
	if ! sim_loaded; then
		cc_out="cc failed: sim=${sim:-?} (want LOADED)
"
		cc_ok=0
	fi
	for kv in data_warning_threshold_bytes_long=-2 data_limit_threshold_bytes_long=-2 data_rapid_notification_bool=false; do
		k=${kv%%=*}
		v=${kv#*=}
		cmd phone cc set-value -p "$k" "$v" >/dev/null 2>&1
		got=$(cc_value "$k")
		if [ "$got" = "$v" ]; then
			cc_out="${cc_out}cc: $k=$got
"
		else
			cc_out="${cc_out}cc failed: $k=${got:-?} (want $v)
"
			cc_ok=0
		fi
	done
}

rounds=0
cc_start=$(date +%s 2>/dev/null)
while :; do
	rounds=$((rounds + 1))
	cc_round
	[ $cc_ok = 1 ] && break
	# the clock bounds the wait; the round count only guards against a date that prints nothing
	cc_now=$(date +%s 2>/dev/null)
	[ $((${cc_now:-0} - ${cc_start:-0})) -ge "$CC_WAIT" ] && break
	[ $rounds -gt "$CC_WAIT" ] && break
	sleep 1
done
cc_now=$(date +%s 2>/dev/null)
printf '%s' "$cc_out"
if [ $cc_ok = 1 ]; then
	echo "cc wait: rounds=$rounds seconds=$((${cc_now:-0} - ${cc_start:-0}))"
else
	fail=1
fi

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
