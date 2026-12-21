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
			return fmt.Errorf("缺少 %s，且 %s 的 SHA-256（%s）与内置固定哈希（%s）不符", root.ManifestFile, rel, apkSHA, fallback)
		}
		return fmt.Errorf("读不出 %s: %v", root.ManifestFile, err)
	}
	var mf struct {
		Files map[string]ManifestFile `json:"files"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF")), &mf); err != nil {
		return fmt.Errorf("解析不了 %s: %v", root.ManifestFile, err)
	}
	want, ok := mf.Files[rel]
	if !ok {
		if strings.EqualFold(apkSHA, fallback) {
			return nil
		}
		return fmt.Errorf("%s 缺少 %s 条目，且 SHA-256（%s）与内置固定哈希（%s）不符", root.ManifestFile, rel, apkSHA, fallback)
	}
	wantSHA := strings.ToLower(strings.TrimSpace(want.SHA256))
	if !contract.IsSHA256Hex(wantSHA) || want.Size <= 0 {
		return fmt.Errorf("%s 里 %s 的校验条目无效", root.ManifestFile, rel)
	}
	if apkSize != want.Size || !strings.EqualFold(apkSHA, wantSHA) {
		return fmt.Errorf("%s 与 %s 不符（大小 %d/%d，SHA-256 %s/%s）", rel, root.ManifestFile, apkSize, want.Size, apkSHA, wantSHA)
	}
	return nil
}

func (s Service) Payload() (PayloadInfo, bool) {
	apkPath := s.Root.InstallerAPK()
	b, err := os.ReadFile(apkPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.warn("应用安装器跳过: 读不出 %s: %v", apkPath, err)
		}
		return PayloadInfo{}, false
	}
	if len(b) == 0 {
		s.warn("应用安装器跳过: %s 为空", apkPath)
		return PayloadInfo{}, false
	}
	apkSum := sha256.Sum256(b)
	apkSHA := hex.EncodeToString(apkSum[:])
	if err := s.VerifyManifest(int64(len(b)), apkSHA); err != nil {
		s.warn("应用安装器跳过: %v", err)
		return PayloadInfo{}, false
	}
	mf, err := apk.ReadManifest(apkPath)
	if err != nil {
		s.warn("应用安装器跳过: %s 不是有效的 APK: %v", apkPath, err)
		return PayloadInfo{}, false
	}
	if mf.Package != Package || mf.VersionCode <= 0 {
		s.warn("应用安装器跳过: %s 的包名或版本号不对（%q，%d）", apkPath, mf.Package, mf.VersionCode)
		return PayloadInfo{}, false
	}
	if apkSHA != s.fallbackSHA256() {
		s.warn("应用安装器跳过: 该 APK 尚未与特权权限白名单一起验证（SHA-256 %s）", apkSHA)
		return PayloadInfo{}, false
	}
	return PayloadInfo{
		APKPath: apkPath,
		APKSHA:  apkSHA,
		XMLSHA:  XMLSHA(),
	}, true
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
