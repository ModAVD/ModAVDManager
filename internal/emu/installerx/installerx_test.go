package installerx

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestInstallerXAttemptKeepsPendingUntilVerified(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	s := Service{Root: r}
	const index = 1
	if err := os.MkdirAll(avd.Dir(r, index), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                      string
		report, probe             adb.Result
		check, pending, err, boot bool
	}{
		{"installed", adb.Result{Out: "RESULT installed"}, adb.Result{}, false, false, false, true},
		{"rolled back", adb.Result{Code: 1, Out: "RESULT failed"}, adb.Result{}, false, false, true, false},
		{"unsafe", adb.Result{Code: 1, Out: "RESULT unsafe"}, adb.Result{}, false, true, true, false},
		{"busy", adb.Result{Code: 1, Out: "RESULT busy"}, adb.Result{}, false, true, true, false},
		{"interrupted and verified", adb.Result{Code: 1}, adb.Result{Out: "RESULT safe"}, true, false, true, false},
		{"lost acknowledgement of install", adb.Result{Code: -1}, adb.Result{Out: "RESULT installed"}, true, false, false, true},
		{"interrupted and unverified", adb.Result{Code: 1}, adb.Result{Code: 1}, true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Begin(index, ""); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Finish(index, false) })
			checked := false
			boot, err := s.FinishAttempt(index, tc.report, func() adb.Result {
				checked = true
				return tc.probe
			})
			if boot != tc.boot || (err != nil) != tc.err || checked != tc.check ||
				s.Pending(index) != tc.pending || errors.Is(err, ErrUnsafe) != tc.pending {
				t.Fatalf("boot=%t err=%v checked=%t pending=%t", boot, err, checked, s.Pending(index))
			}
		})
	}
}

// writeMinimalAPK writes a valid APK ZIP containing a minimal binary AndroidManifest.xml with the given package name
// and versionCode (sufficient for internal/apk.ReadManifest).
func writeMinimalAPK(t *testing.T, path, pkg string, versionCode uint32) []byte {
	t.Helper()
	le16 := func(b []byte, v int) []byte { return binary.LittleEndian.AppendUint16(b, uint16(v)) }
	le32 := func(b []byte, v uint32) []byte { return binary.LittleEndian.AppendUint32(b, v) }
	chunk := func(typ, hdrSize int, hdr, body []byte) []byte {
		c := le16(nil, typ)
		c = le16(c, hdrSize)
		c = le32(c, uint32(8+len(hdr)+len(body)))
		return append(append(c, hdr...), body...)
	}
	strs := []string{"versionCode", "package", "manifest", pkg}
	var sdata, offsets []byte
	for _, s := range strs {
		offsets = le32(offsets, uint32(len(sdata)))
		n16 := len(utf16.Encode([]rune(s)))
		sdata = append(sdata, byte(n16), byte(len(s)))
		sdata = append(append(sdata, s...), 0)
	}
	for len(sdata)%4 != 0 {
		sdata = append(sdata, 0)
	}
	spHdr := le32(nil, uint32(len(strs)))
	spHdr = le32(spHdr, 0)
	spHdr = le32(spHdr, 0x100) // utf8Flag
	spHdr = le32(spHdr, uint32(28+len(offsets)))
	spHdr = le32(spHdr, 0)
	sp := chunk(0x0001, 28, spHdr, append(offsets, sdata...))

	resMap := chunk(0x0180, 8, nil, le32(nil, 0x0101021B))

	const noIdx = 0xFFFFFFFF
	attrEntry := func(name, raw uint32, typ byte, val uint32) []byte {
		a := le32(nil, noIdx) // namespace
		a = le32(a, name)
		a = le32(a, raw)
		a = le16(a, 8) // value size
		a = append(a, 0, typ)
		a = le32(a, val)
		return a
	}
	var ext []byte
	ext = le32(ext, noIdx) // namespace
	ext = le32(ext, 2)     // "manifest"
	ext = le16(ext, 20)    // attributeStart
	ext = le16(ext, 20)    // attributeSize
	ext = le16(ext, 2)     // attributeCount
	ext = le16(ext, 0)     // idIndex
	ext = le16(ext, 0)     // classIndex
	ext = le16(ext, 0)     // styleIndex
	ext = append(ext, attrEntry(1, 3, 0x03, 3)...)
	ext = append(ext, attrEntry(0, noIdx, 0x10, versionCode)...)
	startHdr := le32(le32(nil, 1), noIdx)
	start := chunk(0x0102, 16, startHdr, ext)

	manifest := chunk(0x0003, 8, nil, append(append(sp, resMap...), start...))

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(manifest); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseInstallerXProbeAndNeedsInstall(t *testing.T) {
	want := PayloadInfo{
		APKSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		XMLSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}

	got, ok := ParseProbe("apk=" + want.APKSHA + "\nxml=" + want.XMLSHA + "\nnative=0\n")
	if !ok {
		t.Fatal("expected probe parse ok")
	}
	if NeedsInstall(want, got) {
		t.Fatal("exact match with no stock installer should not need install")
	}

	gotNative, ok := ParseProbe("apk=" + want.APKSHA + "\nxml=" + want.XMLSHA + "\nnative=1\n")
	if !ok || !NeedsInstall(want, gotNative) {
		t.Fatal("stock installer still present must trigger install")
	}

	gotAbsent, ok := ParseProbe("apk=\nxml=\nnative=1\n")
	if !ok || !NeedsInstall(want, gotAbsent) {
		t.Fatal("absent apk/xml must trigger install")
	}

	if _, ok := ParseProbe("partial output"); ok {
		t.Fatal("incomplete output should not parse as ok")
	}
}

func TestInstallerXPayloadValidation(t *testing.T) {
	if !contract.IsSHA256Hex(PinnedSHA256) {
		t.Fatalf("pinned sha256 must be valid 64-char hex: %q", PinnedSHA256)
	}

	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	fallback := PinnedSHA256
	newSvc := func() (Service, *logx.Collector) {
		col := &logx.Collector{}
		return Service{Root: r, Log: logx.New(col.Sink()), FallbackSHA256: func() string { return fallback }}, col
	}

	s, _ := newSvc()
	if _, ok := s.Payload(); ok {
		t.Fatal("missing apk should report ok=false")
	}

	// Non-APK / truncated bytes must be rejected.
	if err := os.MkdirAll(filepath.Dir(r.InstallerAPK()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.InstallerAPK(), []byte("not-a-zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Payload(); ok {
		t.Fatal("invalid zip apk must be rejected")
	}

	writeManifest := func(files map[string]ManifestFile) {
		raw, err := json.Marshal(map[string]any{"schema": 1, "files": files})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.ManifestPath(), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Valid minimal APK, but no modavd-manifest.json and hash does not match the pinned release hash -> rejected.
	apkBytes := writeMinimalAPK(t, r.InstallerAPK(), root.InstallerPackage, 2609)
	sum := sha256.Sum256(apkBytes)
	apkSHA := hex.EncodeToString(sum[:])

	s, col := newSvc()
	if _, ok := s.Payload(); ok {
		t.Fatal("missing manifest with unpinned APK must be rejected")
	}
	if joined := strings.Join(col.Messages(), "\n"); !strings.Contains(joined, "缺少整包清单") || strings.Contains(joined, apkSHA) {
		t.Fatalf("expected a missing-manifest warning without hash details, got: %q", joined)
	}

	if err := s.VerifyManifest(int64(len(apkBytes)), apkSHA); !strings.Contains(errs.OutputOf(err), apkSHA) || !strings.Contains(errs.OutputOf(err), fallback) {
		t.Fatalf("missing actual or expected checksum in diagnostic: %v", errs.OutputOf(err))
	}

	// Manifest exists without components/installerx-revived.apk entry and hash does not match pinned hash -> rejected.
	writeManifest(map[string]ManifestFile{
		"tools/modavd.exe": {Size: 123, SHA256: apkSHA},
	})
	s, col = newSvc()
	if _, ok := s.Payload(); ok {
		t.Fatal("manifest missing installer entry with unpinned APK must be rejected")
	}
	if joined := strings.Join(col.Messages(), "\n"); !strings.Contains(joined, "清单没有登记此安装器") || strings.Contains(joined, apkSHA) {
		t.Fatalf("expected warning mentioning missing manifest entry, got: %q", joined)
	}

	// When the APK matches the pinned release hash, both missing manifest and manifest-without-entry are accepted.
	origFallback := fallback
	fallback = apkSHA
	t.Cleanup(func() { fallback = origFallback })

	s, _ = newSvc()
	info, ok := s.Payload()
	if !ok || info.APKPath != r.InstallerAPK() || info.APKSHA != apkSHA || !contract.IsSHA256Hex(info.XMLSHA) {
		t.Fatalf("manifest without entry should accept APK matching pinned hash: %+v ok=%v", info, ok)
	}
	if info.XMLSHA != XMLSHA() {
		t.Fatalf("payload XMLSHA = %q, want %q", info.XMLSHA, XMLSHA())
	}
	if err := os.Remove(r.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Payload(); !ok {
		t.Fatal("missing manifest should accept APK matching pinned hash")
	}

	// Even when the APK matches the fallback hash, an explicit manifest mismatch MUST reject it.
	writeManifest(map[string]ManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(apkBytes)), SHA256: "0000000000000000000000000000000000000000000000000000000000000000"},
	})
	if _, ok := s.Payload(); ok {
		t.Fatal("manifest sha256 mismatch must be rejected even if APK matches fallback hash")
	}

	// Mismatched size in manifest must be rejected.
	writeManifest(map[string]ManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(apkBytes)) + 1, SHA256: apkSHA},
	})
	if _, ok := s.Payload(); ok {
		t.Fatal("manifest size mismatch must be rejected")
	}

	// The package checksum does not establish compatibility with the privileged-permission allowlist.
	fallback = origFallback
	writeManifest(map[string]ManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(apkBytes)), SHA256: apkSHA},
	})
	s, col = newSvc()
	if info, ok = s.Payload(); ok || !strings.Contains(strings.Join(col.Messages(), "\n"), "尚未与所需权限一起验证") {
		t.Fatalf("unreviewed APK should be rejected despite the matching manifest: %+v ok=%v", info, ok)
	}

	// Matching manifest entry still rejects wrong package name or versionCode 0.
	badPkgBytes := writeMinimalAPK(t, r.InstallerAPK(), "com.example.other", 10)
	badPkgSum := sha256.Sum256(badPkgBytes)
	writeManifest(map[string]ManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(badPkgBytes)), SHA256: hex.EncodeToString(badPkgSum[:])},
	})
	if _, ok := s.Payload(); ok {
		t.Fatal("wrong package name must be rejected")
	}

	zeroVerBytes := writeMinimalAPK(t, r.InstallerAPK(), root.InstallerPackage, 0)
	zeroVerSum := sha256.Sum256(zeroVerBytes)
	writeManifest(map[string]ManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(zeroVerBytes)), SHA256: hex.EncodeToString(zeroVerSum[:])},
	})
	if _, ok := s.Payload(); ok {
		t.Fatal("zero versionCode must be rejected")
	}

	// Corrupt manifest must be rejected even if APK matches pinned hash.
	writeMinimalAPK(t, r.InstallerAPK(), root.InstallerPackage, 2609)
	fallback = apkSHA
	if err := os.WriteFile(r.ManifestPath(), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Payload(); ok {
		t.Fatal("corrupt manifest must be rejected")
	}

	if got := ParseResult("copying...\nRESULT installed\n"); got != "installed" {
		t.Fatalf("ParseResult = %q", got)
	}
	if strings.Contains(ProbeScript, "'") {
		t.Fatalf("ProbeScript must not contain single quotes: %s", ProbeScript)
	}
	if !strings.Contains(ProbeScript, "GooglePackageInstaller/*.apk") || !strings.Contains(ProbeScript, "PackageInstaller/*.apk") {
		t.Fatalf("ProbeScript must check stock .apk files, not bare directories: %s", ProbeScript)
	}
	if XMLSHA() != "92e8c617cb47a48a482da3598d3a629c0d8c99b393b8f9b44cc1448b00054a88" {
		t.Fatalf("PermissionsXML SHA-256 changed: %s", XMLSHA())
	}
}

func TestRecoveryErrorDetails(t *testing.T) {
	err := RecoveryError(2, "true", ErrUnsafe)
	if !NeedsRecovery(err) {
		t.Fatal("recovery error must be marked as installer recovery")
	}
	if got := errs.DetailsOf(err)[errs.QemuRunning]; got != "true" {
		t.Fatalf("qemu running detail = %q", got)
	}
	if err := RecoveryError(2, "false", ErrUnsafe); !strings.Contains(err.Error(), "实例已关机") {
		t.Fatalf("offline advice missing: %v", err)
	}
}
