package guest

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/playstore"
)

const (
	nextStoreAPK       = "/product/priv-app/Phonesky/Phonesky.apk"
	nextAPEX           = "/product/apex/com.google.android.gmssystem.prodvic.apex"
	nextGSF            = "/system_ext/priv-app/GoogleServicesFramework/GoogleServicesFramework.apk"
	nextStoreCert      = "/product/etc/security/fsverity/play_store_fsi_cert.der"
	nextStoreXML       = "/product/etc/permissions/privapp-permissions-modavd-phonesky.xml"
	nextStub           = "/product/app/LicenseChecker"
	nextProductOverlay = "overlay /product overlay rw,lowerdir=/product,upperdir=/mnt/scratch/overlay/product/upper,workdir=/mnt/scratch/overlay/product/work 0 0\n"
	nextOverlay        = nextProductOverlay + "overlay /system_ext overlay rw,lowerdir=/system_ext,upperdir=/mnt/scratch/overlay/system_ext/upper 0 0\n"
)

func nextUpper(root, target string) string {
	part, rel, _ := strings.Cut(strings.TrimPrefix(target, "/"), "/")
	return root + "/mnt/scratch/overlay/" + part + "/upper/" + rel
}

func nextPSGuest(t *testing.T) *psGuest {
	t.Helper()
	g := newPSGuest(t)
	g.write(g.root+"/proc/mounts", nextOverlay)
	files := playstore.NextFiles()
	for i, f := range files {
		data := []string{"store", "services", "gsf", "cert"}[i]
		g.write(g.dir+"/"+f.Name, data)
		sum := sha256.Sum256([]byte(data))
		files[i].SHA256 = hex.EncodeToString(sum[:])
	}
	g.write(g.dir+"/files.txt", playstore.ManifestFor(files))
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
	g.write(g.root+nextAPEX, "stock services")
	g.write(g.root+nextGSF, "stock gsf")
	g.checkNext("status", "absent")
	g.write(g.dir+"/play_store_fsi_cert.der", "tampered")
	g.checkNext("install", "bad-file")
	g.write(g.dir+"/play_store_fsi_cert.der", "cert")
	g.write(g.root+"/proc/mounts", "/dev/block/dm-1 /product ext4 rw 0 0\n")
	g.checkNext("install", "not-writable")
	g.checkNext("status", "absent")
	g.write(g.root+"/proc/mounts", nextProductOverlay)
	g.checkNext("install", "not-writable")
	g.write(g.root+"/proc/mounts", nextOverlay)
	g.checkNext("install", "installed")
	g.checkNext("status", "installed")
	xml, _ := g.read(g.root + nextStoreXML)
	if !strings.Contains(xml, `privapp-permissions package="com.android.vending"`) || !strings.Contains(xml, "android.permission.QUERY_ADVANCED_PROTECTION_MODE") || strings.Count(xml, "<permission ") != 40 {
		t.Fatal(xml)
	}
	// Model the upper layer, then refresh the merged view on the cold boot.
	upper := g.root + "/mnt/scratch/overlay/product/upper"
	targets := []string{nextStoreAPK, nextAPEX, nextGSF, nextStoreCert, nextStoreXML}
	for _, path := range targets {
		data, ok := g.read(g.root + path)
		if !ok {
			t.Fatal(path)
		}
		g.write(nextUpper(g.root, path), data)
	}
	g.write(upper+"/app/LicenseChecker", "")
	g.write(upper+"/priv-app/PartnerSetupPrebuilt/PartnerSetupPrebuilt.apk", "original")
	g.checkNext("uninstall", "reboot")
	for _, path := range append(targets, nextStub) {
		if _, err := os.Stat(filepath.FromSlash(nextUpper(g.root, path))); !os.IsNotExist(err) {
			t.Fatalf("left %s: %v", path, err)
		}
	}
	for _, path := range targets {
		if err := os.Remove(filepath.FromSlash(g.root + path)); err != nil {
			t.Fatal(err)
		}
	}
	g.write(g.root+nextStub+"/LicenseChecker.apk", "placeholder")
	g.write(g.root+nextAPEX, "stock services")
	g.write(g.root+nextGSF, "stock gsf")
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
	for _, path := range []string{nextStoreAPK, nextAPEX, nextGSF, nextStoreCert, nextStoreXML} {
		for _, suffix := range []string{"", ".new"} {
			if _, ok := g.read(g.root + path + suffix); ok {
				t.Fatal("left " + path + suffix)
			}
		}
	}
}

func TestPlayStoreNextUpgrade(t *testing.T) {
	g := nextPSGuest(t)
	if err := os.RemoveAll(g.root + nextStub); err != nil {
		t.Fatal(err)
	}
	g.write(g.root+nextStoreAPK, "old store")
	g.write(g.root+nextStoreXML, "old grants")
	g.write(g.root+nextStoreCert, "cert")
	g.write(g.root+nextAPEX, "stock services")
	g.write(g.root+nextGSF, "stock gsf")
	g.checkNext("status", "partial")
	g.checkNext("install", "installed")
	g.checkNext("status", "installed")
	for path, want := range map[string]string{nextAPEX: "services", nextGSF: "gsf", nextStoreAPK: "store"} {
		if got, _ := g.read(g.root + path); got != want {
			t.Fatal(path, got)
		}
	}
	g.write(g.root+nextGSF, "stock gsf")
	g.checkNext("status", "partial")
	g.write(g.root+nextGSF, "gsf")
	g.write(g.root+nextAPEX, "stock services")
	g.checkNext("status", "partial")
}

func TestPlayStoreNextRejectPaths(t *testing.T) {
	g := nextPSGuest(t)
	list, _ := g.read(g.dir + "/files.txt")
	for _, path := range []string{nextAPEX, nextGSF} {
		g.write(g.dir+"/files.txt", strings.Replace(list, path, "/product/other", 1))
		g.checkNext("install", "bad-file")
	}
	g.write(g.dir+"/files.txt", list+"extra /product/other hash\n")
	g.checkNext("uninstall", "bad-file")
	g.write(g.dir+"/files.txt", list)
	g.write(g.root+"/chcon.fail", "/product/apex/")
	g.checkNext("install", "failed")
	g.checkNext("status", "absent")
}
