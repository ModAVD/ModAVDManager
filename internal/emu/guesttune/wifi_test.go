package guesttune

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// TestNextWiFiCommand runs the guest's command with a fake Android: a network Android gave up for lack of internet is
// saved again (ModAVD/ModAVD#897), anything else that is there already is left alone.
func TestNextWiFiCommand(t *testing.T) {
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	const fake = `
cmd() {
	case $2 in
	list-networks) [ ! -f ./dump ] || echo '1  VirtWifi  open' ;;
	*) shift; echo "$*" >> ./calls ;;
	esac
}
dumpsys() { cat ./dump; }
`
	body, ok := strings.CutPrefix(nextWiFiCommand, "su 0 sh -c '")
	if !ok || strings.Count(body, "'") != 1 || !strings.HasSuffix(body, "'") {
		t.Fatalf("not one quoted script: %s", nextWiFiCommand)
	}
	body = strings.Replace(strings.TrimSuffix(body, "'"), "/sys/", "./sys/", 1)
	entry := func(ssid, status, auto string) string {
		return "* ID: 1 SSID: \"" + ssid + "\" PROVIDER-NAME: null\n NetworkSelectionStatus " + status +
			"\n cname=android.uid.system:1000 allowAutojoin=" + auto + " mostRecentlyConnected=true\n"
	}
	const (
		on   = "NETWORK_SELECTION_ENABLED"
		gone = "NETWORK_SELECTION_PERMANENTLY_DISABLED\n mNetworkSelectionDisableReason NETWORK_SELECTION_DISABLED_NO_INTERNET_PERMANENT"
		add  = "add-network VirtWifi open\n"
	)
	for _, c := range []struct {
		name, dump, out, calls string
		noWiFi                 bool
	}{
		{name: "no Wi-Fi NIC", noWiFi: true, out: "none"},
		{name: "first boot", out: "added", calls: add},
		{name: "saved", dump: entry("VirtWifi", on, "true"), out: "saved"},
		{name: "given up", dump: entry("AndroidWifi", on, "true") + entry("VirtWifi", gone, "true"), out: "restored", calls: add + "start-scan\n"},
		{name: "another network given up", dump: entry("AndroidWifi", gone, "true") + entry("VirtWifi", on, "true"), out: "saved"},
		{name: "given up, auto-connect off", dump: entry("VirtWifi", gone, "false"), out: "saved"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if !c.noWiFi {
				if err := os.MkdirAll(filepath.Join(dir, "sys/class/net/wlan0/lower_eth1"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if c.dump != "" {
				if err := os.WriteFile(filepath.Join(dir, "dump"), []byte(c.dump), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(sh, "-c", fake+body)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if got := strings.TrimSpace(string(out)); err != nil || got != c.out {
				t.Errorf("got %q (%v), want %q", got, err, c.out)
			}
			if calls, _ := os.ReadFile(filepath.Join(dir, "calls")); string(calls) != c.calls {
				t.Errorf("calls:\n%swant:\n%s", calls, c.calls)
			}
		})
	}
}

// Before the module has made wlan0 the network is saved all the same, once.
func TestSaveNextWiFiCommand(t *testing.T) {
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	body, ok := strings.CutPrefix(saveNextWiFiCommand, "su 0 sh -c '")
	if !ok || strings.Count(body, "'") != 1 || !strings.HasSuffix(body, "'") {
		t.Fatalf("not one quoted script: %s", saveNextWiFiCommand)
	}
	run := func(dir, fake string) string {
		cmd := exec.Command(sh, "-c", fake+strings.TrimSuffix(body, "'"))
		cmd.Dir = dir
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	const works = `
cmd() {
	case $2 in
	list-networks) [ ! -f ./calls ] || echo '1  VirtWifi  open' ;;
	*) shift; echo "$*" >> ./calls ;;
	esac
}
`
	dir := t.TempDir()
	for range 2 {
		if got := run(dir, works); got != "saved" {
			t.Fatalf("got %q", got)
		}
	}
	if calls, _ := os.ReadFile(filepath.Join(dir, "calls")); string(calls) != "add-network VirtWifi open\n" {
		t.Errorf("calls: %q", calls)
	}
	if got := run(t.TempDir(), "cmd() { echo 'No networks'; }\n"); got == "saved" {
		t.Error("a network that is not in the list counts as saved")
	}
}
