package emu

// Bundled guest package installer InstallerX-Revived (ModAVD/ModAVD#294).
//
// When the package carries components/installerx-revived.apk and an x86_64 instance boots with the writable system
// overlay (the execution bridge's boot marker), installerx.sh installs the APK into /system/priv-app/InstallerXRevived
// with its 4-permission privapp allowlist XML and removes the stock PackageInstaller so Android's
// "There must be exactly one installer" boot check picks com.rosan.installer.x.revived as the sole system installer.
//
// New instances piggyback this onto the execution bridge's install pass right before its cold boot (zero extra boots);
// existing bridged instances pick it up (and future APK updates) together with updateBridge. After boot,
// setupGuestInstaller idempotently grants POST_NOTIFICATIONS while leaving launcher icon visibility to the user.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/apk"
	"modavd/internal/guest"
	"modavd/internal/root"
)

const (
	installerXPackage = root.InstallerPackage
	// installerXPinnedSHA256 matches ModAVD's tools/pubrel/config/components.SHA256SUMS.txt for
	// InstallerX-Revived 26.09 (InstallerX-Revived-online-26.09.apk). Used as the trusted fallback when
	// modavd-manifest.json is missing or predates components/installerx-revived.apk.
	installerXPinnedSHA256 = "fe7ac4737885a0426042222e27ed0a637e481e72c742ebe09142fd51448ae85b"

	installerXGuestDir      = "/data/local/tmp/modavd-installerx"
	installerXApkTarget     = "/system/priv-app/InstallerXRevived/InstallerXRevived.apk"
	installerXXmlTarget     = "/system/etc/permissions/privapp-permissions-com.rosan.installer.x.revived.xml"
	installerXPushTimeout   = 2 * time.Minute
	installerXScriptTimeout = 2 * time.Minute
)

// installerXPermissionsXML is the exact API 34 privileged-permission allowlist verified on Android 14 with
// ro.control_privapp_permissions=enforce (READ_INSTALLED_SESSION_PATHS and MANAGE_APP_OPS_MODES are signature|installer
// permissions granted automatically once this package is the sole system installer).
const installerXPermissionsXML = `<?xml version="1.0" encoding="utf-8"?>
<permissions>
    <privapp-permissions package="com.rosan.installer.x.revived">
        <permission name="android.permission.INSTALL_PACKAGES" />
        <permission name="android.permission.DELETE_PACKAGES" />
        <permission name="android.permission.MANAGE_USERS" />
        <permission name="android.permission.UPDATE_APP_OPS_STATS" />
    </privapp-permissions>
</permissions>
`

// installerXProbeScript reads the installed APK hash, XML hash and whether any stock PackageInstaller APK is still
// present (matching dir_has_apk in installerx.sh so an empty leftover directory does not falsely count as an installer).
const installerXProbeScript = `s1=$(sha256sum ` + installerXApkTarget + ` 2>/dev/null); echo "apk=${s1%% *}"; ` +
	`s2=$(sha256sum ` + installerXXmlTarget + ` 2>/dev/null); echo "xml=${s2%% *}"; ` +
	`n=0; for f in /system/priv-app/GooglePackageInstaller/*.apk /system/priv-app/PackageInstaller/*.apk; do [ -f "$f" ] && n=1; done; echo "native=$n"`

// errInstallerXUnsafe signals that installerx.sh left the guest with 0 or 2+ system installer APKs after a failed
// rollback; callers must skip the cold boot and surface recovery advice instead of bootlooping Android.
var errInstallerXUnsafe = errors.New("installerx unsafe installer state")

// Hooks for tests (without a running emulator).
var (
	installerXInstallHook    = (*Manager).installGuestInstaller
	installerXOutdatedHook   = (*Manager).installerXOutdated
	installerXFallbackSHA256 = installerXPinnedSHA256
)

type installerXPayloadInfo struct {
	APKPath string
	APKSHA  string
	XMLSHA  string
}

type installerXManifestFile struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func installerXXMLSHA() string {
	sum := sha256.Sum256([]byte(installerXPermissionsXML))
	return hex.EncodeToString(sum[:])
}

func (m *Manager) warnInstallerX(format string, args ...any) {
	if m.Log != nil {
		m.Log.Warnf(format, args...)
	}
}

// verifyInstallerXManifest requires a trusted hash before replacing the guest's stock PackageInstaller:
//   - when modavd-manifest.json exists and lists components/installerx-revived.apk, both size and SHA-256 must match;
//   - when modavd-manifest.json or that entry is absent, the APK must match the pinned release SHA-256
//     (installerXFallbackSHA256); otherwise deployment is skipped before touching the guest.
func (m *Manager) verifyInstallerXManifest(apkSize int64, apkSHA string) error {
	rel := "components/" + root.InstallerAPKName
	data, err := root.ReadFileShared(m.Root.ManifestPath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if strings.EqualFold(apkSHA, installerXFallbackSHA256) {
				return nil
			}
			return fmt.Errorf("缺少 %s，且 %s 的 SHA-256（%s）与内置固定哈希（%s）不符", root.ManifestFile, rel, apkSHA, installerXFallbackSHA256)
		}
		return fmt.Errorf("读不出 %s: %v", root.ManifestFile, err)
	}
	var mf struct {
		Files map[string]installerXManifestFile `json:"files"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF")), &mf); err != nil {
		return fmt.Errorf("解析不了 %s: %v", root.ManifestFile, err)
	}
	want, ok := mf.Files[rel]
	if !ok {
		if strings.EqualFold(apkSHA, installerXFallbackSHA256) {
			return nil
		}
		return fmt.Errorf("%s 缺少 %s 条目，且 SHA-256（%s）与内置固定哈希（%s）不符", root.ManifestFile, rel, apkSHA, installerXFallbackSHA256)
	}
	wantSHA := strings.ToLower(strings.TrimSpace(want.SHA256))
	if !isSHA256Hex(wantSHA) || want.Size <= 0 {
		return fmt.Errorf("%s 里 %s 的校验条目无效", root.ManifestFile, rel)
	}
	if apkSize != want.Size || !strings.EqualFold(apkSHA, wantSHA) {
		return fmt.Errorf("%s 与 %s 不符（大小 %d/%d，SHA-256 %s/%s）", rel, root.ManifestFile, apkSize, want.Size, apkSHA, wantSHA)
	}
	return nil
}

func (m *Manager) installerXPayload() (installerXPayloadInfo, bool) {
	apkPath := m.Root.InstallerAPK()
	b, err := os.ReadFile(apkPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			m.warnInstallerX("应用安装器跳过: 读不出 %s: %v", apkPath, err)
		}
		return installerXPayloadInfo{}, false
	}
	if len(b) == 0 {
		m.warnInstallerX("应用安装器跳过: %s 为空", apkPath)
		return installerXPayloadInfo{}, false
	}
	apkSum := sha256.Sum256(b)
	apkSHA := hex.EncodeToString(apkSum[:])
	if err := m.verifyInstallerXManifest(int64(len(b)), apkSHA); err != nil {
		m.warnInstallerX("应用安装器跳过: %v", err)
		return installerXPayloadInfo{}, false
	}
	mf, err := apk.ReadManifest(apkPath)
	if err != nil {
		m.warnInstallerX("应用安装器跳过: %s 不是有效的 APK: %v", apkPath, err)
		return installerXPayloadInfo{}, false
	}
	if mf.Package != installerXPackage || mf.VersionCode <= 0 {
		m.warnInstallerX("应用安装器跳过: %s 的包名或版本号不对（%q，%d）", apkPath, mf.Package, mf.VersionCode)
		return installerXPayloadInfo{}, false
	}
	return installerXPayloadInfo{
		APKPath: apkPath,
		APKSHA:  apkSHA,
		XMLSHA:  installerXXMLSHA(),
	}, true
}

type installerXProbe struct {
	APKSHA string
	XMLSHA string
	Native bool
}

func parseInstallerXProbe(out string) (installerXProbe, bool) {
	var p installerXProbe
	seenAPK, seenXML, seenNative := false, false, false
	for _, line := range outputLines(out) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "apk="):
			seenAPK = true
			p.APKSHA = strings.ToLower(strings.TrimPrefix(line, "apk="))
		case strings.HasPrefix(line, "xml="):
			seenXML = true
			p.XMLSHA = strings.ToLower(strings.TrimPrefix(line, "xml="))
		case line == "native=1":
			seenNative, p.Native = true, true
		case line == "native=0":
			seenNative, p.Native = true, false
		}
	}
	return p, seenAPK && seenXML && seenNative
}

func installerXNeedsInstall(want installerXPayloadInfo, got installerXProbe) bool {
	return got.APKSHA != want.APKSHA || got.XMLSHA != want.XMLSHA || got.Native
}

// installerXOutdated: the booted guest runs on a writable bridged system, components/installerx-revived.apk is present,
// and the guest is missing it, has an older copy, or still has a stock PackageInstaller in /system/priv-app.
func (m *Manager) installerXOutdated(ctx context.Context, i int) bool {
	if !regularFile(bridgeMarker(m.Root, i)) {
		return false
	}
	want, ok := m.installerXPayload()
	if !ok {
		return false
	}
	if bridgeGuest(m, ctx, i) != bridgeProp {
		return false
	}
	res := m.shell(ctx, i, installerXProbeScript, bridgeGuestHashTimeout)
	if res.Code != 0 {
		return false
	}
	got, parsed := parseInstallerXProbe(res.Out)
	return parsed && installerXNeedsInstall(want, got)
}

func parseInstallerXResult(out string) string {
	for _, line := range outputLines(out) {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "RESULT "); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

// installGuestInstaller pushes InstallerX-Revived and its privapp allowlist XML into the instance's writable system
// overlay and removes the stock PackageInstaller. Returns changed=true when files were written and a cold boot is
// needed to load them. Does nothing (changed=false, nil) when components/installerx-revived.apk is not present.
func (m *Manager) installGuestInstaller(ctx context.Context, i int) (bool, error) {
	want, ok := m.installerXPayload()
	if !ok {
		return false, nil
	}
	serial := m.Root.Ports().Serial(i)
	if res := m.shell(ctx, i, "su 0 rm -rf "+installerXGuestDir+" && mkdir -p "+installerXGuestDir, 0); res.Code != 0 {
		return false, fmt.Errorf("建不了 %s: %s", installerXGuestDir, orText(tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
	}
	defer func() {
		m.shell(ctx, i, "su 0 rm -rf "+installerXGuestDir, 0)
	}()

	tmpDir, err := os.MkdirTemp("", "modavd-installerx-*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmpDir)

	scriptPath, err := guest.LocalFile(filepath.Join(tmpDir, "script"), guest.InstallerX)
	if err != nil {
		return false, err
	}
	xmlPath := filepath.Join(tmpDir, "privapp-permissions.xml")
	if err := os.WriteFile(xmlPath, []byte(installerXPermissionsXML), 0o644); err != nil {
		return false, err
	}
	wantPath := filepath.Join(tmpDir, "want.txt")
	if err := os.WriteFile(wantPath, []byte(want.APKSHA+" "+want.XMLSHA+"\n"), 0o644); err != nil {
		return false, err
	}

	pushes := []struct{ local, remote string }{
		{scriptPath, installerXGuestDir + "/installerx.sh"},
		{wantPath, installerXGuestDir + "/want.txt"},
		{xmlPath, installerXGuestDir + "/privapp-permissions.xml"},
		{want.APKPath, installerXGuestDir + "/InstallerXRevived.apk"},
	}
	for _, p := range pushes {
		res := m.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: installerXPushTimeout, Reregister: true},
			"push", p.local, p.remote)
		if res.Code != 0 {
			return false, fmt.Errorf("推送 %s 失败: %s", filepath.Base(p.remote), orText(tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
		}
	}

	res := m.su(ctx, i, "sh "+installerXGuestDir+"/installerx.sh install "+installerXGuestDir, installerXScriptTimeout)
	switch got := parseInstallerXResult(res.Out); got {
	case "installed":
		return true, nil
	case "unchanged":
		return false, nil
	case "unsafe":
		detail := orText(tail(joinNonEmptyLines(res.Out, " | "), 240), fmt.Sprintf("退出码 %d", res.Code))
		return false, fmt.Errorf("%w: %s", errInstallerXUnsafe, detail)
	default:
		detail := orText(tail(joinNonEmptyLines(res.Out, " | "), 240), fmt.Sprintf("退出码 %d", res.Code))
		return false, fmt.Errorf("%s（%s）", orText(got, "failed"), detail)
	}
}

// setupGuestInstaller runs installerx.sh postboot on bridged instances: on every boot it applies a fabricated Settings
// overlay so the system "Disable" button cannot disable the sole system installer (preventing a cold-boot crash) and
// hides its desktop icon (only the launcher alias; ModAVD/ModAVD#331), and once per instance it grants
// POST_NOTIFICATIONS. Best effort: never fails boot; a failure to hide the icon is only logged (tried again next boot).
func (m *Manager) setupGuestInstaller(ctx context.Context, i int) {
	if !regularFile(bridgeMarker(m.Root, i)) {
		return
	}
	remote, ok := m.pushGuestScript(ctx, i, guest.InstallerX)
	if !ok {
		return
	}
	res := m.su(ctx, i, "sh "+remote+" postboot", 0)
	if why, failed := installerXLauncherFailure(res.Out); failed {
		m.Log.Infof("实例 %d 没能藏起应用安装器的桌面图标，下次开机再试: %s", i, orText(tail(why, 200), "没有输出"))
	}
	if res.Code != 0 {
		m.Log.Debugf("实例 %d 应用安装器开机收尾未完成: %s", i, orText(tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
		return
	}
	if parseInstallerXResult(res.Out) == "ok" {
		m.Log.Debugf("实例 %d 应用安装器: %s 通知权限已就位", i, installerXPackage)
	}
}

// installerXLauncherFailure is the reason in installerx.sh postboot's "LAUNCHER failed <why>" line, failed false when
// there is none (hidden, or not run because InstallerX is not the system one).
func installerXLauncherFailure(out string) (why string, failed bool) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "LAUNCHER failed"); ok {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}
