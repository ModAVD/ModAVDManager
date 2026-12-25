package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// TestNetProbeCheckNetworks runs the real check on a guest with Wi-Fi and mobile data at the same time
// (ModAVD/ModAVD#834). The fake Android judges a network when it is created: with the stock probe it fails, with the
// fallback it validates, unless the host has no internet.
func TestNetProbeCheckNetworks(t *testing.T) {
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	b, err := Script(NetProbe)
	if err != nil {
		t.Fatal(err)
	}
	const url = "https://probe.test/generate_204"
	// dumpsys lists mobile data first, as Android does when it came up before Wi-Fi.
	fake := `
sleep() { :; }
log() { :; }
settings() {
	case $1 in
	get) cat ./url 2>/dev/null || echo null ;;
	put) echo "$4" > ./url ;;
	delete) rm -f ./url ;;
	esac
}
verdict() {
	if [ -f ./works ] || { [ -f ./url ] && [ ! -f ./offline ]; }; then echo EVER_EVALUATED\&IS_VALIDATED; else echo EVER_EVALUATED; fi
}
svc() {
	echo "$1 $2" >> ./svc
	case $2 in
	disable) rm -f "./net-$1" ;;
	enable) verdict > "./net-$1" ;;
	esac
}
cmd() {
	case $2 in
	list-networks) echo '1  VirtWifi  open' ;;
	add-network) echo "add $3 $4" >> ./svc ;;
	esac
}
dumpsys() {
	[ "$1" = wifi ] && { cat ./wifi; return; }
	[ -f ./net-data ] && echo "  NetworkAgentInfo{ni{MOBILE} Score($(cat ./net-data)) nc{[ Transports: CELLULAR Capabilities: INTERNET]}}"
	[ -f ./net-wifi ] && echo "  NetworkAgentInfo{ni{WIFI} Score($(cat ./net-wifi)) nc{[ Transports: WIFI Capabilities: NOT_METERED&INTERNET]}}"
	return 0
}
`
	const both = "data disable\ndata enable\nwifi disable\nwifi enable\n"
	// what dumpsys wifi says of a saved network
	saved := func(ssid, reason, auto string) string {
		return "- DSBLE ID: 1 SSID: \"" + ssid + "\" PROVIDER-NAME: null\n NetworkSelectionStatus X\n mNetworkSelectionDisableReason " + reason +
			"\n cname=android.uid.system:1000 allowAutojoin=" + auto + " mostRecentlyConnected=true\n"
	}
	const gone = "NETWORK_SELECTION_DISABLED_NO_INTERNET_PERMANENT"
	for _, c := range []struct {
		name string
		up   []string
		flag string // works: the stock probe is fine; offline: no probe works
		svc  string
		out  string
		url  bool
		wifi string // dumpsys wifi
	}{
		{"both, stock probe works", []string{"data", "wifi"}, "works", "", "result: unchanged: the stock probe validated", false, ""},
		{"both, stock probe fails", []string{"data", "wifi"}, "", both,
			"result: switched: the stock probe failed, validated with the fallback probe after reconnecting wifi", true, ""},
		{"both, no internet", []string{"data", "wifi"}, "offline", both,
			"result: failed: not validated with the fallback probe either (failed), setting removed", false, ""},
		{"Wi-Fi only", []string{"wifi"}, "", "wifi disable\nwifi enable\n",
			"result: switched: the stock probe failed, validated with the fallback probe after reconnecting wifi", true, ""},
		{"mobile data only", []string{"data"}, "", "data disable\ndata enable\n",
			"result: switched: the stock probe failed, validated with the fallback probe after reconnecting cellular", true, ""},
		// Android gives a network up for good when its first check fails (ModAVD/ModAVD#897)
		{"Wi-Fi given up", []string{"wifi"}, "", "wifi disable\nadd VirtWifi open\nwifi enable\n",
			"result: switched: the stock probe failed, validated with the fallback probe after reconnecting wifi", true,
			saved("AndroidWifi", "NETWORK_SELECTION_ENABLE", "true") + saved("VirtWifi", gone, "true")},
		{"another network given up", []string{"wifi"}, "", "wifi disable\nwifi enable\n",
			"result: switched: the stock probe failed, validated with the fallback probe after reconnecting wifi", true,
			saved("VirtWifi", "NETWORK_SELECTION_ENABLE", "true") + saved("AndroidWifi", gone, "true")},
		{"Wi-Fi given up, auto-connect off", []string{"wifi"}, "", "wifi disable\nwifi enable\n",
			"result: switched: the stock probe failed, validated with the fallback probe after reconnecting wifi", true,
			saved("VirtWifi", gone, "false")},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, data string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("wifi", c.wifi)
			verdict := "EVER_EVALUATED"
			if c.flag == "works" {
				verdict += "&IS_VALIDATED"
			}
			for _, net := range c.up {
				write("net-"+net, verdict)
			}
			if c.flag != "" {
				write(c.flag, "")
			}
			cmd := exec.Command(sh, "-c", fake+string(b), "netprobe", "check", url)
			cmd.Dir = dir
			out, _ := cmd.Output()
			if got := strings.TrimSpace(string(out)); got != c.out {
				t.Errorf("got  %q\nwant %q", got, c.out)
			}
			svc, _ := os.ReadFile(filepath.Join(dir, "svc"))
			if string(svc) != c.svc {
				t.Errorf("reconnects:\n%swant:\n%s", svc, c.svc)
			}
			if _, err := os.Stat(filepath.Join(dir, "url")); (err == nil) != c.url {
				t.Errorf("probe URL saved = %t, want %t", err == nil, c.url)
			}
		})
	}
}
