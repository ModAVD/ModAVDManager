package guest

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	nextStoreAPK  = "/product/priv-app/Phonesky/Phonesky.apk"
	nextStoreCert = "/product/etc/security/fsverity/play_store_fsi_cert.der"
	nextStoreXML  = "/product/etc/permissions/privapp-permissions-modavd-phonesky.xml"
	nextStub      = "/product/app/LicenseChecker"
	nextOverlay   = "overlay /product overlay rw,lowerdir=/product,upperdir=/mnt/scratch/overlay/product/upper,workdir=/mnt/scratch/overlay/product/work 0 0\n"
)

func nextPSGuest(t *testing.T) *psGuest {
	t.Helper()
	g := newPSGuest(t)
	g.write(g.root+"/proc/mounts", nextOverlay)
	g.write(g.dir+"/Phonesky.apk", "store")
	g.write(g.dir+"/play_store_fsi_cert.der", "cert")
	g.write(g.dir+"/files.txt", fmt.Sprintf("Phonesky.apk %s %x\nplay_store_fsi_cert.der %s %x\n",
		nextStoreAPK, sha256.Sum256([]byte("store")), nextStoreCert, sha256.Sum256([]byte("cert"))))
	return g
}

func (g *psGuest) checkNext(action, want string) {
	g.t.Helper()
	if got, out := g.runScript(PlayStoreNext, action); got != want {
		g.t.Fatalf("%s: got %q, want %q\n%s", action, got, want, out)
	}
}

func TestPlayStoreNextScript(t *testing.T) {
	g := nextPSGuest(t)
	g.checkNext("status", "absent")
	g.write(g.dir+"/play_store_fsi_cert.der", "tampered")
	g.checkNext("install", "bad-file")
	g.write(g.dir+"/play_store_fsi_cert.der", "cert")
	g.write(g.root+"/proc/mounts", "/dev/block/dm-1 /product ext4 rw 0 0\n")
	g.checkNext("install", "not-writable")
	g.checkNext("status", "absent")
	g.write(g.root+"/proc/mounts", nextOverlay)
	g.checkNext("install", "installed")
	g.checkNext("status", "installed")
	xml, _ := g.read(g.root + nextStoreXML)
	if !strings.Contains(xml, `privapp-permissions package="com.android.vending"`) || !strings.Contains(xml, "android.permission.INSTALL_PACKAGES") {
		t.Fatal(xml)
	}
	// Model the upper layer, then refresh the merged view on the cold boot.
	upper := g.root + "/mnt/scratch/overlay/product/upper"
	targets := []string{nextStoreAPK, nextStoreCert, nextStoreXML}
	for _, path := range targets {
		data, ok := g.read(g.root + path)
		if !ok {
			t.Fatal(path)
		}
		g.write(upper+strings.TrimPrefix(path, "/product"), data)
	}
	g.write(upper+"/app/LicenseChecker", "")
	g.write(upper+"/priv-app/PartnerSetupPrebuilt/PartnerSetupPrebuilt.apk", "original")
	g.checkNext("uninstall", "reboot")
	for _, path := range append(targets, nextStub) {
		if _, err := os.Stat(filepath.FromSlash(upper + strings.TrimPrefix(path, "/product"))); !os.IsNotExist(err) {
			t.Fatalf("left %s: %v", path, err)
		}
	}
	for _, path := range targets {
		if err := os.Remove(filepath.FromSlash(g.root + path)); err != nil {
			t.Fatal(err)
		}
	}
	g.write(g.root+nextStub+"/LicenseChecker.apk", "placeholder")
	g.checkNext("uninstall", "gone")
	g.checkNext("status", "absent")
	log, _ := g.read(g.root + "/pm.log")
	if !strings.Contains(log, "uninstall-system-updates com.android.vending") || !strings.Contains(log, "enable com.android.vending") || strings.Contains(log, "com.google.android.") {
		t.Fatal(log)
	}
	if data, _ := g.read(upper + "/priv-app/PartnerSetupPrebuilt/PartnerSetupPrebuilt.apk"); data != "original" {
		t.Fatal(data)
	}
}

func TestPlayStoreNextScriptUndo(t *testing.T) {
	g := nextPSGuest(t)
	g.write(g.root+"/mv.fail", "privapp-permissions")
	g.checkNext("install", "failed")
	g.checkNext("status", "absent")
	for _, path := range []string{nextStoreAPK, nextStoreCert, nextStoreXML} {
		for _, suffix := range []string{"", ".new"} {
			if _, ok := g.read(g.root + path + suffix); ok {
				t.Fatal("left " + path + suffix)
			}
		}
	}
}
