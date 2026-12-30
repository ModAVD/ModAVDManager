package report

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"modavd/internal/root"
)

// A user build of Android 37 (the new engine's images) trusts the adb keys saved in the guest's /data/misc/adb/adb_keys.
// The emulator writes the public key of <emulator user dir>\adbkey into the instance's initrd as the bootconfig entry
// androidboot.qemu.adb.pubkey, and the guest saves that key on the first boot of a new instance only (measured on
// flow-b: a later boot with another key in initrd still trusted the saved one). adb itself signs with
// %USERPROFILE%\.android\adbkey (plus ADB_VENDOR_KEYS). On a new instance, when the two are not the same key, every adb
// command answers "unauthorized" (ModAVD/ModAVD#662); on an older one a mismatch alone proves nothing. The report shows
// whether they are, by a short fingerprint of each public key: the keys themselves, and the private adbkey, are never
// read or printed.

// initrdTailBytes is how much of the end of initrd is read: the bootconfig is text appended at the end.
const initrdTailBytes = 64 << 10

var bootconfigPubkey = regexp.MustCompile(`androidboot\.qemu\.adb\.pubkey="([^"\s]+)`)

// adbKeyEnvs are the environment variables that decide which key the emulator and adb use, in the order the section
// lists them.
var adbKeyEnvs = []string{"ANDROID_EMULATOR_HOME", "ANDROID_PREFS_ROOT", "ANDROID_SDK_HOME", "ANDROID_USER_HOME", "ADB_VENDOR_KEYS"}

// pubkeyFingerprint is the first 8 bytes of the SHA-256 of the base64-decoded key blob, in hex.
func pubkeyFingerprint(b64 string) (string, bool) {
	blob, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		blob, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(b64, "="))
	}
	if err != nil || len(blob) == 0 {
		return "", false
	}
	sum := sha256.Sum256(blob)
	return hex.EncodeToString(sum[:8]), true
}

// bootconfigFingerprint is the fingerprint of the last androidboot.qemu.adb.pubkey in text: the base64 token before the
// first space of its value (what follows is "user@host").
func bootconfigFingerprint(text string) (string, bool) {
	all := bootconfigPubkey.FindAllStringSubmatch(text, -1)
	if len(all) == 0 {
		return "", false
	}
	return pubkeyFingerprint(all[len(all)-1][1])
}

// pubFileFingerprint is the fingerprint of an adbkey.pub: its first whitespace-separated token is the base64 key.
// exists=false for a file that is not there; ok=false for one with no key in it.
func pubFileFingerprint(path string) (fp string, exists, ok bool) {
	b, err := root.ReadFileShared(path)
	if err != nil {
		return "", !errors.Is(err, os.ErrNotExist), false
	}
	f := strings.Fields(strings.TrimPrefix(string(b), "\ufeff"))
	if len(f) == 0 {
		return "", true, false
	}
	fp, ok = pubkeyFingerprint(f[0])
	return fp, true, ok
}

// initrdFingerprint reads the last initrdTailBytes of path and returns the fingerprint of the key in its bootconfig.
func initrdFingerprint(path string) (string, error) {
	f, err := root.OpenShared(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > initrdTailBytes {
		if _, err := f.Seek(-initrdTailBytes, io.SeekEnd); err != nil {
			return "", err
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, initrdTailBytes))
	if err != nil {
		return "", err
	}
	fp, ok := bootconfigFingerprint(string(b))
	if !ok {
		return "", errors.New("末尾 64 KiB 里没有 androidboot.qemu.adb.pubkey（initrd 不是这台实例开机用的，或者模拟器没写公钥）")
	}
	return fp, nil
}

// emulatorUserDir is where the emulator looks for adbkey: ANDROID_EMULATOR_HOME, else ANDROID_PREFS_ROOT or
// ANDROID_SDK_HOME (its .android folder when there is one), else %USERPROFILE%\.android. "" when none of them gives a
// folder.
func (c *collector) emulatorUserDir() string {
	if v := c.getenv("ANDROID_EMULATOR_HOME"); v != "" {
		return v
	}
	for _, k := range []string{"ANDROID_PREFS_ROOT", "ANDROID_SDK_HOME"} {
		if v := c.getenv(k); v != "" {
			if d := filepath.Join(v, ".android"); exists(d) {
				return d
			}
			return v
		}
	}
	return c.adbUserDir()
}

// adbUserDir is %USERPROFILE%\.android, where adb keeps the key it signs with; "" without USERPROFILE.
func (c *collector) adbUserDir() string {
	if p := c.getenv("USERPROFILE"); p != "" {
		return filepath.Join(p, ".android")
	}
	return ""
}

// adbKeyLines are the lines of the new-engine instance's adb key check: the variables that are set, the fingerprint of
// the key the emulator gave the guest (initrd of instanceDir), and whether adb's own and the emulator user directory's
// adbkey.pub are that key.
// added: every cold start adds adb's own key to the guest's list (emu.GuestPrepares), so it need not be the emulator's.
func (c *collector) adbKeyLines(instanceDir string, added bool) []string {
	lines := []string{"  adb 密钥（新实例第一次开机时，客体记下模拟器写进 initrd 的公钥，以后认的是客体自己存下的那份，所以老实例对不上不一定有问题；这里只列指纹，不列密钥）："}
	if added {
		lines = []string{"  adb 密钥（每次冷启动，管理器都把 adb 用的公钥放进内存盘，由客体加进自己的授权名单，所以它和 initrd 里的不必一致；名单里原来没有、这次加上了的，模拟器日志里有 modavd: adb key added；这里只列指纹，不列密钥）："}
	}
	var set []string
	for _, k := range adbKeyEnvs {
		if v := c.getenv(k); v != "" {
			set = append(set, k+"="+v)
		}
	}
	if len(set) == 0 {
		lines = append(lines, "    环境变量（本程序的）：ANDROID_EMULATOR_HOME、ANDROID_PREFS_ROOT、ANDROID_SDK_HOME、ANDROID_USER_HOME、ADB_VENDOR_KEYS 都没设")
	} else {
		for _, s := range set {
			lines = append(lines, "    环境变量（本程序的）："+s)
		}
	}
	guest, err := initrdFingerprint(filepath.Join(instanceDir, "initrd"))
	switch {
	case err == nil:
		lines = append(lines, "    initrd 里交给客体的公钥：指纹 "+guest)
	case errors.Is(err, os.ErrNotExist):
		lines = append(lines, "    initrd 里交给客体的公钥：initrd 没有这个文件")
		guest = ""
	default:
		lines = append(lines, "    initrd 里交给客体的公钥：读不到（"+errText(err)+"）")
		guest = ""
	}
	adbDir, emuDir := c.adbUserDir(), c.emulatorUserDir()
	lines = append(lines, c.pubKeyLine(true, added, adbDir, guest))
	switch {
	case emuDir == "":
		lines = append(lines, "    模拟器用的用户目录：USERPROFILE 没设，找不到")
	case strings.EqualFold(filepath.Clean(emuDir), filepath.Clean(adbDir)):
		lines = append(lines, "    模拟器用的用户目录：和 adb 用的是同一个目录")
	default:
		lines = append(lines, c.pubKeyLine(false, added, emuDir, guest))
	}
	return lines
}

// pubKeyLine is one adbkey.pub in dir against the guest's fingerprint ("" when that could not be read); adbSide says
// whether dir is the one adb signs with (else the emulator's), added is adbKeyLines's.
func (c *collector) pubKeyLine(adbSide, added bool, dir, guest string) string {
	var label string
	switch {
	case dir == "" && adbSide:
		return "    adb 用的用户目录：USERPROFILE 没设，找不到"
	case dir == "":
		return "    模拟器用的用户目录：USERPROFILE 没设，找不到"
	case adbSide:
		label = fmt.Sprintf("    adb 用的用户目录（%s）的 adbkey.pub：", dir)
	default:
		label = fmt.Sprintf("    模拟器用的用户目录（%s）的 adbkey.pub：", dir)
	}
	fp, exists, ok := pubFileFingerprint(filepath.Join(dir, "adbkey.pub"))
	var what string
	switch {
	case !exists:
		what = "没有这个文件"
	case !ok:
		what = "读不出公钥"
	case guest == "":
		what = fmt.Sprintf("指纹 %s（initrd 的读不到，没法比）", fp)
	case fp == guest:
		what = fmt.Sprintf("指纹 %s，一致", fp)
	case adbSide && added:
		what = fmt.Sprintf("指纹 %s，和 initrd 的不一致，不影响连接", fp)
	default:
		what = fmt.Sprintf("指纹 %s，不一致", fp)
	}
	return label + what
}
