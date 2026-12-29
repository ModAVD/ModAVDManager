// Package installerx owns the bundled InstallerX-Revived system installer deployment, its recovery state machine,
// payload validation and the guest script wrapper. It does not import modavd/internal/emu; Manager binds the
// instance's guest I/O, locks, boot state and bridge operations through Service callbacks.
package installerx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/ksu"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	Package = root.InstallerPackage
	// PinnedSHA256 matches the InstallerX-Revived release PinnedVersion in ModAVD's component checksums.
	// Review PermissionsXML against every replacement release, on both Android versions, before updating this hash.
	PinnedSHA256  = "fe7ac4737885a0426042222e27ed0a637e481e72c742ebe09142fd51448ae85b"
	PinnedVersion = "26.09"

	GuestDir      = "/data/local/tmp/modavd-installerx"
	PendingName   = "modavd-installerx-pending"
	ParkedMarker  = "modavd-installerx-writable-system"
	BackupDir     = "modavd-installerx-backups"
	BackupRef     = "pending"
	ApkTarget     = "/system/priv-app/InstallerXRevived/InstallerXRevived.apk"
	XmlTarget     = "/system/etc/permissions/privapp-permissions-com.rosan.installer.x.revived.xml"
	PushTimeout   = 2 * time.Minute
	ScriptTimeout = 2 * time.Minute

	UnsafeReason    = "installer_unsafe"
	KeepStockAction = "keep-stock-installer"
	BridgeProp      = "libmodavd_bridge.so"

	guestHashTimeout = 15 * time.Second
)

// ErrUnsafe means the installer layout could not be verified after deployment.
var ErrUnsafe = errors.New("installerx unsafe installer state")

// PermissionsXML is the exact API 34 privileged-permission allowlist verified on Android 14 with
// ro.control_privapp_permissions=enforce (READ_INSTALLED_SESSION_PATHS and MANAGE_APP_OPS_MODES are signature|installer
// permissions granted automatically once this package is the sole system installer).
//
// API 37 (CE2A.260420.051.A2) enforces it as well. Its framework-res.apk still marks the same four of the requested
// permissions as privileged, and the instance starts with exactly this list. One missing entry stops system_server.
const PermissionsXML = `<?xml version="1.0" encoding="utf-8"?>
<permissions>
    <privapp-permissions package="com.rosan.installer.x.revived">
        <permission name="android.permission.INSTALL_PACKAGES" />
        <permission name="android.permission.DELETE_PACKAGES" />
        <permission name="android.permission.MANAGE_USERS" />
        <permission name="android.permission.UPDATE_APP_OPS_STATS" />
    </privapp-permissions>
</permissions>
`

// ProbeScript reads the installed APK hash, XML hash and whether any stock PackageInstaller APK is still
// present (matching dir_has_apk in installerx.sh so an empty leftover directory does not falsely count as an installer).
const ProbeScript = `s1=$(sha256sum ` + ApkTarget + ` 2>/dev/null); echo "apk=${s1%% *}"; ` +
	`s2=$(sha256sum ` + XmlTarget + ` 2>/dev/null); echo "xml=${s2%% *}"; ` +
	`n=0; for f in /system/priv-app/GooglePackageInstaller/*.apk /system/priv-app/PackageInstaller/*.apk; do [ -f "$f" ] && n=1; done; echo "native=$n"`

type PayloadInfo struct {
	APKPath string
	APKSHA  string
	XMLSHA  string
}

type ManifestFile struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Probe struct {
	APKSHA string
	XMLSHA string
	Native bool
}

// RecoveryResult carries the bridge command result fields InstallerX recovery reads and updates.
type RecoveryResult struct {
	Index            int
	Action           string
	ExitCode         int
	Installed        bool
	Message          string
	LogFile          string
	Restarted        bool
	Stopped          bool
	Warnings         []string
	OverlayBackupDir string
}

// Service binds InstallerX deployment and recovery to one Manager's root, log, ADB and lifecycle hooks.
type Service struct {
	Root *root.Root
	Log  *logx.Logger
	ADB  *adb.Client

	Shell              func(context.Context, int, string, time.Duration) adb.Result
	Su                 func(context.Context, int, string, time.Duration) adb.Result
	PushGuestScript    func(context.Context, int, string) (string, bool)
	GuestBoot          func(context.Context, int) (bool, string, bool)
	GuestBridge        func(context.Context, int) string
	FindQemu           func(int) (bool, error)
	BridgeFindQemu     func(int) (bool, error)
	LockHeld           func(int, string) bool
	TryOperationLock   func(int, string) (unlock func(), ok bool, err error)
	StartStockRecovery func(context.Context, int) (launched bool, warnings []string, err error)
	StopBridge         func(context.Context, int, *RecoveryResult) error
	RecoverHook        func(context.Context, int, string, string) error
	FallbackSHA256     func() string

	// The new engine (next.go): the guest of one instance, and staging a module for its next cold boot. rooted is false
	// on the first boot of a new instance, which has no ksud yet.
	GuestAt       func(context.Context, *avd.Instance) ksu.GuestIO
	InstallModule func(ctx context.Context, g ksu.GuestIO, rooted bool, files []ksu.ModuleFile) error
}

func XMLSHA() string {
	sum := sha256.Sum256([]byte(PermissionsXML))
	return hex.EncodeToString(sum[:])
}

func ParseProbe(out string) (Probe, bool) {
	var p Probe
	seenAPK, seenXML, seenNative := false, false, false
	for _, line := range contract.OutputLines(out) {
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

func NeedsInstall(want PayloadInfo, got Probe) bool {
	return got.APKSHA != want.APKSHA || got.XMLSHA != want.XMLSHA || got.Native
}

func ParseResult(out string) string {
	for _, line := range contract.OutputLines(out) {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "RESULT "); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

func NeedsRecovery(err error) bool {
	return errs.DetailsOf(err)[errs.Reason] == UnsafeReason
}

func RecoveryError(i int, running string, cause error) *errs.Error {
	err := errs.Wrap(errs.NotReady, cause, fmt.Sprintf("实例 %d 的应用安装器状态待恢复，已阻止冷启动", i))
	switch running {
	case "true":
		err.WithAdvice(fmt.Sprintf("保持实例运行，执行 modavd bridge %d recover-installer 恢复应用安装器", i))
	case "false":
		err.WithAdvice(fmt.Sprintf("实例已关机，运行 modavd bridge %d recover-installer 备份旧覆盖层并从原版系统恢复", i))
	default:
		err.WithAdvice(fmt.Sprintf("执行 modavd bridge %d recover-installer，命令会根据实例的开机状态选择恢复方式", i))
	}
	return errs.WithDetails(err, map[string]string{errs.Reason: UnsafeReason, errs.QemuRunning: running})
}

func OfflineAfterStop(i int) string {
	return fmt.Sprintf("用 modavd stop %d 关机，再运行 modavd bridge %d recover-installer 备份旧覆盖层并从原版系统恢复", i, i)
}

func ManualRecovery(i int) string {
	return fmt.Sprintf("实例关机后，按文档备份系统覆盖层，再运行 modavd bridge %d recover-installer", i)
}

func (s Service) warn(format string, args ...any) {
	if s.Log != nil {
		s.Log.Warnf(format, args...)
	}
}

func (s Service) fallbackSHA256() string {
	if s.FallbackSHA256 != nil {
		return s.FallbackSHA256()
	}
	return PinnedSHA256
}

func resultDetail(res adb.Result) string {
	return contract.OrText(contract.Tail(joinNonEmptyLines(res.Out, " | "), 400), fmt.Sprintf("退出码 %d", res.Code))
}

func ResultDetail(res adb.Result) string { return resultDetail(res) }

func joinNonEmptyLines(out, sep string) string {
	var lines []string
	for _, line := range contract.OutputLines(out) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, sep)
}
