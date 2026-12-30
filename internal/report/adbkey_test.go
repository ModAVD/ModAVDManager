package report

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// fakeKey is a public key blob (not a real adb key) as the base64 text adbkey.pub starts with, and its fingerprint.
func fakeKey(seed byte) (b64, fp string) {
	blob := make([]byte, 524)
	for i := range blob {
		blob[i] = seed + byte(i*7)
	}
	sum := sha256.Sum256(blob)
	return base64.StdEncoding.EncodeToString(blob), hex.EncodeToString(sum[:8])
}

func TestPubkeyFingerprint(t *testing.T) {
	b64, want := fakeKey(1)
	if got, ok := pubkeyFingerprint(b64); !ok || got != want {
		t.Errorf("padded: %q %v, want %q", got, ok, want)
	}
	if got, ok := pubkeyFingerprint(strings.TrimRight(b64, "=")); !ok || got != want {
		t.Errorf("unpadded: %q %v, want %q", got, ok, want)
	}
	if len(want) != 16 {
		t.Errorf("fingerprint %q is not 8 bytes", want)
	}
	for _, bad := range []string{"", "not base64 !!", "="} {
		if got, ok := pubkeyFingerprint(bad); ok {
			t.Errorf("%q: fingerprint %q", bad, got)
		}
	}
}

func TestBootconfigFingerprint(t *testing.T) {
	first, _ := fakeKey(1)
	second, want := fakeKey(2)
	text := "binary\x00junk\nandroidboot.qemu.adb.pubkey=\"" + first + " old@host\"\n" +
		"androidboot.hardware=ranchu\nandroidboot.qemu.adb.pubkey=\"" + second + " user@host\"\n#BOOTCONFIG\n"
	if got, ok := bootconfigFingerprint(text); !ok || got != want {
		t.Errorf("the last key counts: %q %v, want %q", got, ok, want)
	}
	if _, ok := bootconfigFingerprint("androidboot.hardware=ranchu\n#BOOTCONFIG\n"); ok {
		t.Error("a fingerprint without a key")
	}
}

// adbKeyFixture is an instance dir with an initrd that carries guestKey, and the environment of a user whose own adb key
// is userKey.
type adbKeyFixture struct {
	c        *collector
	instance string
	home     string
	env      map[string]string
}

func newAdbKeyFixture(t *testing.T, guestKey, userKey string) *adbKeyFixture {
	t.Helper()
	base := testutil.TempDir(t)
	f := &adbKeyFixture{instance: filepath.Join(base, "avd", "mas_6.avd"), home: filepath.Join(base, "home")}
	if err := os.MkdirAll(f.instance, 0o755); err != nil {
		t.Fatal(err)
	}
	if guestKey != "" {
		tail := "androidboot.qemu.adb.pubkey=\"" + guestKey + " user@host\"\n#BOOTCONFIG\n"
		if err := os.WriteFile(filepath.Join(f.instance, "initrd"), append(make([]byte, 100<<10), tail...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if userKey != "" {
		f.writePub(t, filepath.Join(f.home, ".android"), userKey)
	}
	f.env = map[string]string{"USERPROFILE": f.home}
	f.c = &collector{opt: CollectOptions{getenv: func(k string) string { return f.env[k] }}}
	return f
}

func (f *adbKeyFixture) writePub(t *testing.T, dir, key string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "adbkey.pub"), []byte(key+" user@host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *adbKeyFixture) text() string { return strings.Join(f.c.adbKeyLines(f.instance, false), "\n") }

func TestAdbKeyLinesSameKey(t *testing.T) {
	key, fp := fakeKey(3)
	f := newAdbKeyFixture(t, key, key)
	got := f.text()
	for _, want := range []string{"ANDROID_EMULATOR_HOME、ANDROID_PREFS_ROOT、ANDROID_SDK_HOME、ANDROID_USER_HOME、ADB_VENDOR_KEYS 都没设",
		"initrd 里交给客体的公钥：指纹 " + fp, "adb 用的用户目录（" + filepath.Join(f.home, ".android") + "）的 adbkey.pub：指纹 " + fp + "，一致",
		"模拟器用的用户目录：和 adb 用的是同一个目录"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, key) || strings.Contains(got, key[:40]) {
		t.Errorf("the key itself is in the report:\n%s", got)
	}
}

// ANDROID_EMULATOR_HOME sends the emulator to another adbkey: the report names the variable and says the key differs.
func TestAdbKeyLinesEmulatorHomeDiffers(t *testing.T) {
	guestKey, guestFp := fakeKey(4)
	userKey, userFp := fakeKey(5)
	f := newAdbKeyFixture(t, guestKey, userKey)
	emuHome := filepath.Join(filepath.Dir(f.home), "emu-home")
	f.writePub(t, emuHome, guestKey)
	f.env["ANDROID_EMULATOR_HOME"] = emuHome
	f.env["ADB_VENDOR_KEYS"] = `C:\keys`
	got := f.text()
	for _, want := range []string{"环境变量（本程序的）：ANDROID_EMULATOR_HOME=" + emuHome, `环境变量（本程序的）：ADB_VENDOR_KEYS=C:\keys`,
		"adb 用的用户目录（" + filepath.Join(f.home, ".android") + "）的 adbkey.pub：指纹 " + userFp + "，不一致",
		"模拟器用的用户目录（" + emuHome + "）的 adbkey.pub：指纹 " + guestFp + "，一致"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "都没设") {
		t.Errorf("says no variable is set:\n%s", got)
	}
	// Where every cold start adds adb's own key, a different one is no sign of trouble.
	added := strings.Join(f.c.adbKeyLines(f.instance, true), "\n")
	if !strings.Contains(added, "adb key added") || !strings.Contains(added, "指纹 "+userFp+"，和 initrd 的不一致，不影响连接") ||
		strings.Contains(added, "第一次开机") {
		t.Errorf("an instance that gets the key at every start:\n%s", added)
	}
}

// The order of the emulator's user directory: ANDROID_EMULATOR_HOME, then ANDROID_PREFS_ROOT and ANDROID_SDK_HOME with
// their .android folder when it exists, then %USERPROFILE%\.android.
func TestEmulatorUserDir(t *testing.T) {
	f := newAdbKeyFixture(t, "", "")
	prefs, sdk := filepath.Join(f.home, "prefs"), filepath.Join(f.home, "sdkhome")
	if got, want := f.c.emulatorUserDir(), filepath.Join(f.home, ".android"); got != want {
		t.Errorf("default %q, want %q", got, want)
	}
	f.env["ANDROID_SDK_HOME"] = sdk
	if got := f.c.emulatorUserDir(); got != sdk {
		t.Errorf("SDK_HOME without .android: %q, want %q", got, sdk)
	}
	if err := os.MkdirAll(filepath.Join(sdk, ".android"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := f.c.emulatorUserDir(), filepath.Join(sdk, ".android"); got != want {
		t.Errorf("SDK_HOME with .android: %q, want %q", got, want)
	}
	f.env["ANDROID_PREFS_ROOT"] = prefs
	if got := f.c.emulatorUserDir(); got != prefs {
		t.Errorf("PREFS_ROOT before SDK_HOME: %q, want %q", got, prefs)
	}
	f.env["ANDROID_EMULATOR_HOME"] = `Z:\emu`
	if got := f.c.emulatorUserDir(); got != `Z:\emu` {
		t.Errorf("EMULATOR_HOME first: %q", got)
	}
}

func TestAdbKeyLinesMissingFiles(t *testing.T) {
	f := newAdbKeyFixture(t, "", "")
	got := f.text()
	for _, want := range []string{"initrd 里交给客体的公钥：initrd 没有这个文件", "adbkey.pub：没有这个文件", "模拟器用的用户目录：和 adb 用的是同一个目录"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}

	// an initrd with no key in its tail (the key is further than 64 KiB from the end) is said so; the pub file is still shown
	key, fp := fakeKey(6)
	f = newAdbKeyFixture(t, "", key)
	old := "androidboot.qemu.adb.pubkey=\"" + key + " user@host\"\n"
	if err := os.WriteFile(filepath.Join(f.instance, "initrd"), append([]byte(old), make([]byte, 2*initrdTailBytes)...), 0o644); err != nil {
		t.Fatal(err)
	}
	got = f.text()
	if !strings.Contains(got, "initrd 里交给客体的公钥：读不到（") || !strings.Contains(got, "指纹 "+fp+"（initrd 的读不到，没法比）") {
		t.Errorf("key outside the tail:\n%s", got)
	}
	f.env["USERPROFILE"] = ""
	if got := f.text(); !strings.Contains(got, "USERPROFILE 没设") {
		t.Errorf("no USERPROFILE:\n%s", got)
	}
}
