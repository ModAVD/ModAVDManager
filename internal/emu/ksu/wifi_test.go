package ksu

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/guestpatch"
)

func TestNextWiFiInModule(t *testing.T) {
	if NextModuleVersion < 14 {
		t.Fatalf("NextModuleVersion = %d, want >= 14", NextModuleVersion)
	}
	if _, script := NextModuleScripts(LinkerAliasRecord{}, nil, nil); strings.Count(script, NextWiFi) != 1 {
		t.Fatal("post-fs-data.sh does not carry the Wi-Fi hook once")
	}
}

// TestNextWiFiScript runs the hook against a fake sysfs and a small stand-in for virt_wifi.ko.
func TestNextWiFiScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	stock := bytes.Repeat([]byte{7}, 5000)
	patched := bytes.Clone(stock)
	for _, at := range []int{4383, 4625} {
		patched[at], patched[at+1] = 0xb2, 0x0c // 3250 * 100 kbps
	}
	script := strings.NewReplacer(
		"/devices/0000:00:", "/devices/", // no colons in Windows file names
		"/sys/", "./sys/",
		"/vendor/lib/modules/", "./",
		"> /dev/kmsg", ">> ./kmsg",
		nextVirtWiFiSHA, guestpatch.SHA256Hex(stock),
		nextVirtWiFiRateSHA, guestpatch.SHA256Hex(patched),
	).Replace(NextWiFi)
	const link = "ip link set eth1 up\nip link add link eth1 name wlan0 type virt_wifi\n"

	for _, c := range []struct {
		name  string
		nics  []string // network devices in the Wi-Fi slot
		wlan0 bool     // there already
		ko    []byte
		fail  string // the call that fails
		calls string
		kmsg  string // "" for no message at all
	}{
		{name: "no NIC", ko: stock},
		{name: "two NICs in the slot", nics: []string{"eth1", "eth2"}, ko: stock},
		{name: "known module", nics: []string{"eth1"}, ko: stock,
			calls: "rmmod virt_wifi\ninsmod patched\n" + link, kmsg: "<6>modavd: wlan0 on eth1"},
		{name: "another image's module", nics: []string{"eth1"}, ko: patched,
			calls: link, kmsg: "<4>modavd: virt_wifi link speed left as it is\n<6>modavd: wlan0 on eth1"},
		{name: "module in use", nics: []string{"eth1"}, ko: stock, fail: "rmmod virt_wifi",
			calls: "rmmod virt_wifi\n" + link, kmsg: "<4>modavd: virt_wifi link speed left as it is\n<6>modavd: wlan0 on eth1"},
		{name: "patched module refused", nics: []string{"eth1"}, ko: stock, fail: "insmod patched",
			calls: "rmmod virt_wifi\ninsmod patched\ninsmod stock\n" + link,
			kmsg:  "<4>modavd: virt_wifi link speed left as it is\n<6>modavd: wlan0 on eth1"},
		{name: "wlan0 there already", nics: []string{"eth1"}, wlan0: true, ko: stock,
			kmsg: "<4>modavd: wlan0 already exists, Wi-Fi NIC eth1 left alone"},
		{name: "no virt_wifi", nics: []string{"eth1"}, ko: stock, fail: "ip link add link eth1 name wlan0 type virt_wifi",
			calls: "rmmod virt_wifi\ninsmod patched\n" + link, kmsg: "<3>modavd: virt_wifi setup failed, staying on mobile data"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			mkdir := func(rel string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(dir, rel), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			mkdir("module")
			mkdir("sys/class/net")
			for _, nic := range c.nics {
				mkdir("sys/bus/pci/devices/1d.0/virtio9/net/" + nic)
			}
			// The mobile data's NIC sits in another slot and is never touched.
			mkdir("sys/bus/pci/devices/0c.0/virtio8/net/eth0")
			if c.wlan0 {
				mkdir("sys/class/net/wlan0")
			}
			for name, data := range map[string][]byte{"virt_wifi.ko": c.ko, "want-patched": patched, "want-stock": stock} {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			fake := `MODDIR=./module
call() { echo "$*" >> ./calls; [ "$*" != "` + c.fail + `" ]; }
ip() { call ip "$@"; }
rmmod() { call rmmod "$@"; }
insmod() {
  if cmp -s "$1" ./want-patched; then call insmod patched
  elif cmp -s "$1" ./want-stock; then call insmod stock
  else call insmod other; fi
}
`
			cmd := exec.Command(sh, "-c", fake+script)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
				t.Fatalf("script: %v: %s", err, out)
			}
			read := func(name string) string {
				b, _ := os.ReadFile(filepath.Join(dir, name))
				return string(b)
			}
			if got := read("calls"); got != c.calls {
				t.Errorf("calls:\n%swant:\n%s", got, c.calls)
			}
			if got := strings.TrimSpace(read("kmsg")); got != c.kmsg {
				t.Errorf("kmsg %q, want %q", got, c.kmsg)
			}
			if left, _ := os.ReadDir(filepath.Join(dir, "module")); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}
