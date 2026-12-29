package installerx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"modavd/internal/emu/contract"
	"os"
	"strings"

	"modavd/internal/apk"
	"modavd/internal/errs"
	"modavd/internal/root"
)

// VerifyManifest requires a trusted hash before replacing the guest's stock PackageInstaller:
//   - when modavd-manifest.json exists and lists components/installerx-revived.apk, both size and SHA-256 must match;
//   - when modavd-manifest.json or that entry is absent, the APK must match the pinned release SHA-256
//     (FallbackSHA256); otherwise deployment is skipped before touching the guest.
func (s Service) VerifyManifest(apkSize int64, apkSHA string) error {
	fallback := s.fallbackSHA256()
	rel := "components/" + root.InstallerAPKName
	data, err := root.ReadFileShared(s.Root.ManifestPath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if strings.EqualFold(apkSHA, fallback) {
				return nil
			}
			return errs.New(errs.Internal, "缺少整包清单，且随包安装器未通过校验").WithOutput(fmt.Sprintf("缺少 %s，且 %s 的 SHA-256（%s）与内置固定哈希（%s）不符", root.ManifestFile, rel, apkSHA, fallback))
		}
		return errs.New(errs.Internal, "无法读取应用安装器所需的整包清单").WithOutput(fmt.Sprintf("读不出 %s: %v", root.ManifestFile, err))
	}
	var mf struct {
		Files map[string]ManifestFile `json:"files"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF")), &mf); err != nil {
		return errs.New(errs.Internal, "应用安装器所需的整包清单格式有误").WithOutput(fmt.Sprintf("解析不了 %s: %v", root.ManifestFile, err))
	}
	want, ok := mf.Files[rel]
	if !ok {
		if strings.EqualFold(apkSHA, fallback) {
			return nil
		}
		return errs.New(errs.Internal, "整包清单没有登记此安装器，且安装器未通过校验").WithOutput(fmt.Sprintf("%s 缺少 %s 条目，且 SHA-256（%s）与内置固定哈希（%s）不符", root.ManifestFile, rel, apkSHA, fallback))
	}
	wantSHA := strings.ToLower(strings.TrimSpace(want.SHA256))
	if !contract.IsSHA256Hex(wantSHA) || want.Size <= 0 {
		return errs.New(errs.Internal, "整包清单中的应用安装器校验记录无效").WithOutput(fmt.Sprintf("%s 里 %s 的校验条目无效", root.ManifestFile, rel))
	}
	if apkSize != want.Size || !strings.EqualFold(apkSHA, wantSHA) {
		return errs.New(errs.Internal, "随包应用安装器与整包清单不符").WithOutput(fmt.Sprintf("%s 与 %s 不符（大小 %d/%d，SHA-256 %s/%s）", rel, root.ManifestFile, apkSize, want.Size, apkSHA, wantSHA))
	}
	return nil
}

// The warning goes to users; paths, hashes and tool output remain in the normal diagnostic log.
func (s Service) payloadWarning(err error) {
	s.warn("应用安装器跳过: %s", err.Error())
	if s.Log != nil {
		s.Log.Infof("%s", errs.LogText(err))
	}
}

func (s Service) Payload() (PayloadInfo, bool) {
	info, _, err := s.loadPayload()
	if err != nil {
		if !errors.Is(err, errNoPayload) {
			s.payloadWarning(err)
		}
		return PayloadInfo{}, false
	}
	return info, true
}

// errNoPayload: this package carries no InstallerX at all (not a broken one).
var errNoPayload = errors.New("InstallerX is not part of this package")

// loadPayload reads the packaged APK and checks it against the manifest and the reviewed release.
func (s Service) loadPayload() (PayloadInfo, []byte, error) {
	fail := func(err error) (PayloadInfo, []byte, error) { return PayloadInfo{}, nil, err }
	apkPath := s.Root.InstallerAPK()
	b, err := os.ReadFile(apkPath)
	if errors.Is(err, fs.ErrNotExist) {
		return fail(errNoPayload)
	}
	if err != nil {
		return fail(errs.New(errs.Internal, "无法读取随包应用安装器").WithOutput(fmt.Sprintf("读不出 %s: %v", apkPath, err)))
	}
	if len(b) == 0 {
		return fail(errs.New(errs.Internal, "随包应用安装器文件为空").WithOutput(apkPath + ": empty file"))
	}
	apkSum := sha256.Sum256(b)
	apkSHA := hex.EncodeToString(apkSum[:])
	if err := s.VerifyManifest(int64(len(b)), apkSHA); err != nil {
		return fail(err)
	}
	mf, err := apk.ReadManifest(apkPath)
	if err != nil {
		return fail(errs.New(errs.Internal, "随包应用安装器不是有效的安卓安装包").WithOutput(fmt.Sprintf("%s: %v", apkPath, err)))
	}
	if mf.Package != Package || mf.VersionCode <= 0 {
		return fail(errs.New(errs.Internal, "随包应用安装器的标识或版本号不符").WithOutput(fmt.Sprintf("%s: package=%q versionCode=%d", apkPath, mf.Package, mf.VersionCode)))
	}
	if apkSHA != s.fallbackSHA256() {
		return fail(errs.New(errs.Internal, "此版本的应用安装器尚未与所需权限一起验证").WithOutput("unreviewed installer SHA-256: " + apkSHA))
	}
	return PayloadInfo{APKPath: apkPath, APKSHA: apkSHA, XMLSHA: XMLSHA()}, b, nil
}

// Outdated: the booted guest runs on a writable bridged system, components/installerx-revived.apk is present, and
// the guest is missing it, has an older copy, or still has a stock PackageInstaller in /system/priv-app.
func (s Service) Outdated(ctx context.Context, i int) bool {
	if s.KeepsStock(i) || !contract.RegularFile(s.bridgeMarker(i)) {
		return false
	}
	want, ok := s.Payload()
	if !ok {
		return false
	}
	if s.GuestBridge(ctx, i) != BridgeProp {
		return false
	}
	res := s.Shell(ctx, i, ProbeScript, guestHashTimeout)
	if res.Code != 0 {
		return false
	}
	got, parsed := ParseProbe(res.Out)
	return parsed && NeedsInstall(want, got)
}
