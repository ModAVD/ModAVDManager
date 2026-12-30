//go:build windows

package avd

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// classicConfigGolden is config.ini of a default classic create (1080p, 6144 MB, 6 cores,
// automatic 256 GB data disk) at the commit this test was added: CRLF, no BOM, template
// order with the per-instance keys appended. It pins the classic engine's bytes so the
// per-engine split cannot change them. A real change to the classic template has to
// update it on purpose.
var classicConfigGolden = strings.Join([]string{
	"PlayStore.enabled=no", "abi.type=x86_64", "avd.ini.encoding=UTF-8", "disk.cachePartition=yes",
	"disk.cachePartition.size=66MB", "fastboot.forceColdBoot=yes", "fastboot.forceFastBoot=no",
	"hw.accelerometer=yes", "hw.arc=false", "hw.audioInput=no", "hw.audioOutput=no", "hw.battery=yes",
	"hw.camera.back=none", "hw.camera.front=none", "hw.cpu.arch=x86_64", "hw.dPad=no", "hw.gps=no",
	"hw.gpu.enabled=yes", "hw.gpu.mode=host", "hw.gsmModem=yes", "hw.gyroscope=yes",
	"hw.initialOrientation=landscape", "hw.keyboard=yes", "hw.keyboard.lid=yes", "hw.lcd.depth=32",
	"hw.lcd.vsync=60", "hw.mainKeys=yes", "hw.sdCard=no", "hw.sensors.orientation=yes",
	"hw.sensors.proximity=no", "hw.trackBall=no", "hw.useext4=yes", "showDeviceFrame=no",
	"tag.display=Google APIs", "tag.id=google_apis", "target=android-34", "vm.heapSize=192M",
	"avd.id=mas_3", "avd.name=mas_3", "avd.ini.displayname=mas_3", "disk.dataPartition.size=256G",
	"hw.cpu.ncore=6", "hw.ramSize=6144M", "hw.lcd.width=1920", "hw.lcd.height=1080", "hw.lcd.density=280",
	`image.sysdir.1=system-images\android-34\google_apis\x86_64\`, "",
}, "\r\n")

// classicIniGolden is avd\mas_3.ini; %s is the instance directory.
const classicIniGolden = "avd.ini.encoding=UTF-8\r\npath=%s\r\npath.rel=avd\\mas_3.avd\r\ntarget=android-34\r\n"

// classicMetaGolden is mas-avd.json after that create: AUTO-MAS's key order, CRLF, no final
// line break. createdAt comes from the replaced nowISO.
const classicMetaGolden = "{\r\n  \"instances\": {\r\n    \"3\": {\r\n      \"memoryMb\": 6144,\r\n" +
	"      \"initialized\": false,\r\n      \"createdAt\": \"2026-01-02T03:04:05\",\r\n" +
	"      \"dataDiskMode\": \"auto\",\r\n      \"sound\": \"window\"\r\n    }\r\n  }\r\n}"

// TestClassicCreateGolden: a classic create writes exactly the bytes it wrote before the
// engine split (config.ini, mas_<i>.ini, mas-avd.json).
func TestClassicCreateGolden(t *testing.T) {
	r := newRoot(t)
	old := nowISO
	nowISO = func() string { return "2026-01-02T03:04:05" }
	t.Cleanup(func() { nowISO = old })
	if _, err := Create(r, 3, CreateOptions{MemoryMB: 6144, CPU: 6, DataPartitionGB: AutoDataPartitionGB, FPS: 60}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		path string
		want string
	}{
		{"config.ini", ConfigPath(r, 3), classicConfigGolden},
		{"mas_3.ini", IniPath(r, 3), fmt.Sprintf(classicIniGolden, Dir(r, 3))},
		{"mas-avd.json", r.MetadataPath(), classicMetaGolden},
	} {
		got, err := os.ReadFile(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("%s changed:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
