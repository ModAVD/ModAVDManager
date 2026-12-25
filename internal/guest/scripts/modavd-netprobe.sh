#!/system/bin/sh
# modavd-netprobe.sh daemon URL | check URL - switch Android's HTTPS connectivity
# probe to URL only when the stock probe fails in this guest
# (ModAVD/ModAVD#717). Runs as adb shell; no root needed.
#
# Why: on some networks the guest resolves www.google.com to an address it
# cannot reach (an IPv6 one without an IPv6 route, measured in #717). The
# HTTPS probe then times out, Android marks the network PARTIAL_CONNECTIVITY,
# and apps and game downloaders treat it as offline. The host itself may reach
# Google fine, so only the guest's own verdict counts.
#
# What it does (measured 12-18 on the Android 37 Play image, new engine):
#   - nothing when captive_portal_https_url is already set (the user's, or one
#     an earlier boot saved);
#   - waits for Android's first verdict on its internet network, the Wi-Fi one
#     when the guest has both that and mobile data; validated means the stock
#     probe works and nothing changes;
#   - otherwise saves URL and reconnects its networks once. NetworkMonitor reads
#     the probe URL only when a network is created, so without the reconnect
#     the stock URL keeps failing until the next boot;
#   - saves the Wi-Fi network again before it comes back: Android stops joining
#     a network for good when its first check fails (ModAVD/ModAVD#897);
#   - when the network does not validate with URL either (no internet at all),
#     it deletes the setting again, so a later boot starts from the stock probe.
# The saved URL persists, so later boots validate at once with no reconnect.
#
# Prints one line, "result: <what>", and logs it under the tag modavd-netprobe.
# MODAVD_NETPROBE_WAIT (seconds, default 90): how long to wait for a verdict.
set -f
key=captive_portal_https_url
lock=/data/local/tmp/modavd-netprobe.lock

say() {
	echo "result: $1"
	log -t modavd-netprobe -p i "$1" 2>/dev/null
}

number_or() {
	case $1 in
	'' | *[!0-9]* | ?????*) echo "$2" ;;
	*) echo "$1" ;;
	esac
}

if [ "$1" = daemon ]; then
	case $2 in https://*) ;; *) exit 2 ;; esac
	# A repeated boot setup leaves a running check alone.
	exec 9>"$lock" || exit 1
	flock -n 0 <&9 || exit 0
	nohup setsid sh "$0" check "$2" <&9 >/dev/null 2>&1 &
	worker=$!
	sleep 0.1
	# A check that finished during the handshake has its own exit status.
	kill -0 "$worker" 2>/dev/null || wait "$worker"
	exit $?
fi
[ "$1" = check ] || exit 2
url=$2
case $url in https://*) ;; *) exit 2 ;; esac
WAIT=$(number_or "$MODAVD_NETPROBE_WAIT" 90)

transport=
current() { settings get global "$key" 2>/dev/null | tr -d '\r'; }

agents() { dumpsys connectivity 2>/dev/null | tr -d '\r' | grep 'NetworkAgentInfo{' | grep 'INTERNET'; }

# The network to judge. Wi-Fi is Android's default over mobile data. Once Wi-Fi was judged ($transport), mobile data
# never stands in for it: it is still up while Wi-Fi reconnects.
agent() {
	all=$(agents)
	case $all in
	*Transports:\ WIFI*) echo "$all" | grep 'Transports: WIFI' | head -1 ;;
	*) [ "$transport" = wifi ] || echo "$all" | head -1 ;;
	esac
}

# The internet network: validated, failed (evaluated, not validated) or pending
# (not up or not evaluated yet).
state() {
	line=$(agent)
	case $line in
	'') echo pending ;;
	*IS_VALIDATED*) echo validated ;;
	*EVER_EVALUATED*) echo failed ;;
	*) echo pending ;;
	esac
}

# wait_verdict SECONDS: the first verdict, or pending when the time is up
wait_verdict() {
	start=$(date +%s 2>/dev/null)
	n=0
	while :; do
		s=$(state)
		[ "$s" != pending ] && break
		now=$(date +%s 2>/dev/null)
		[ $((${now:-0} - ${start:-0})) -ge "$1" ] && break
		n=$((n + 1))
		[ $n -gt "$1" ] && break
		sleep 1
	done
	echo "$s"
}

# Android gave the saved network up for lack of internet, and the user did not turn its auto-connect off. The test is
# the one of nextWiFiCommand (internal/emu/guesttune/wifi.go).
given_up() {
	dumpsys wifi 2>/dev/null | awk '/ID: [0-9]+ SSID: /{v=/SSID: "VirtWifi"/}
		v&&/DisableReason NETWORK_SELECTION_DISABLED_NO_INTERNET_PERMANENT/{s=1} v&&/allowAutojoin=false/{o=1} END{exit !(s&&!o)}'
}

# Every network that is up, the one to judge last: the others keep failing the stock probe otherwise.
reconnect() {
	all=$(agents)
	case $all in
	*Transports:\ WIFI*) transport=wifi ;;
	*) transport=cellular ;;
	esac
	case $transport$all in
	cellular* | *Transports:\ CELLULAR*) svc data disable && sleep 1 && svc data enable || return 1 ;;
	esac
	[ "$transport" = cellular ] && return 0
	svc wifi disable && sleep 1 || return 1
	if given_up; then cmd wifi add-network VirtWifi open >/dev/null 2>&1; fi
	svc wifi enable
}

[ "$(current)" = null ] || { say "unchanged: the guest has a probe URL"; exit 0; }
verdict=$(wait_verdict "$WAIT")
case $verdict in
validated)
	say "unchanged: the stock probe validated"
	exit 0
	;;
pending)
	say "unchanged: no verdict within $WAIT s"
	exit 0
	;;
esac
# The user may have set one meanwhile.
[ "$(current)" = null ] || { say "unchanged: the guest has a probe URL"; exit 0; }
settings put global "$key" "$url" 2>/dev/null
[ "$(current)" = "$url" ] || { say "failed: could not save the fallback probe"; exit 1; }
reconnect || { say "failed: saved the fallback probe, could not reconnect $transport"; exit 1; }
sleep 2
verdict=$(wait_verdict 40)
if [ "$verdict" = validated ]; then
	say "switched: the stock probe failed, validated with the fallback probe after reconnecting $transport"
	exit 0
fi
settings delete global "$key" >/dev/null 2>&1
say "failed: not validated with the fallback probe either ($verdict), setting removed"
exit 1
