package emu

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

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
	want := installerXPayloadInfo{
		APKSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		XMLSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}

	got, ok := parseInstallerXProbe("apk=" + want.APKSHA + "\nxml=" + want.XMLSHA + "\nnative=0\n")
	if !ok {
		t.Fatal("expected probe parse ok")
	}
	if installerXNeedsInstall(want, got) {
		t.Fatal("exact match with no stock installer should not need install")
	}

	gotNative, ok := parseInstallerXProbe("apk=" + want.APKSHA + "\nxml=" + want.XMLSHA + "\nnative=1\n")
	if !ok || !installerXNeedsInstall(want, gotNative) {
		t.Fatal("stock installer still present must trigger install")
	}

	gotAbsent, ok := parseInstallerXProbe("apk=\nxml=\nnative=1\n")
	if !ok || !installerXNeedsInstall(want, gotAbsent) {
		t.Fatal("absent apk/xml must trigger install")
	}

	if _, ok := parseInstallerXProbe("partial output"); ok {
		t.Fatal("incomplete output should not parse as ok")
	}
}

func TestInstallerXPayloadValidation(t *testing.T) {
	if !isSHA256Hex(installerXPinnedSHA256) {
		t.Fatalf("pinned sha256 must be valid 64-char hex: %q", installerXPinnedSHA256)
	}

	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	newMgr := func() (*Manager, *logx.Collector) {
		col := &logx.Collector{}
		return &Manager{Root: r, Log: logx.New(col.Sink())}, col
	}

	m, _ := newMgr()
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("missing apk should report ok=false")
	}

	// Non-APK / truncated bytes must be rejected.
	if err := os.MkdirAll(filepath.Dir(r.InstallerAPK()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.InstallerAPK(), []byte("not-a-zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("invalid zip apk must be rejected")
	}

	writeManifest := func(files map[string]installerXManifestFile) {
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

	m, col := newMgr()
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("missing manifest with unpinned APK must be rejected")
	}
	if joined := strings.Join(col.Messages(), "\n"); !strings.Contains(joined, "内置固定哈希") {
		t.Fatalf("expected warning mentioning pinned hash, got: %q", joined)
	}

	// Manifest exists without components/installerx-revived.apk entry and hash does not match pinned hash -> rejected.
	writeManifest(map[string]installerXManifestFile{
		"tools/modavd.exe": {Size: 123, SHA256: apkSHA},
	})
	m, col = newMgr()
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("manifest missing installer entry with unpinned APK must be rejected")
	}
	if joined := strings.Join(col.Messages(), "\n"); !strings.Contains(joined, "缺少 components/installerx-revived.apk 条目") {
		t.Fatalf("expected warning mentioning missing manifest entry, got: %q", joined)
	}

	// When the APK matches the pinned release hash, both missing manifest and manifest-without-entry are accepted.
	origFallback := installerXFallbackSHA256
	installerXFallbackSHA256 = apkSHA
	t.Cleanup(func() { installerXFallbackSHA256 = origFallback })

	m, _ = newMgr()
	info, ok := m.installerXPayload()
	if !ok || info.APKPath != r.InstallerAPK() || info.APKSHA != apkSHA || !isSHA256Hex(info.XMLSHA) {
		t.Fatalf("manifest without entry should accept APK matching pinned hash: %+v ok=%v", info, ok)
	}
	if err := os.Remove(r.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.installerXPayload(); !ok {
		t.Fatal("missing manifest should accept APK matching pinned hash")
	}

	// Even when the APK matches the fallback hash, an explicit manifest mismatch MUST reject it.
	writeManifest(map[string]installerXManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(apkBytes)), SHA256: "0000000000000000000000000000000000000000000000000000000000000000"},
	})
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("manifest sha256 mismatch must be rejected even if APK matches fallback hash")
	}

	// Mismatched size in manifest must be rejected.
	writeManifest(map[string]installerXManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(apkBytes)) + 1, SHA256: apkSHA},
	})
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("manifest size mismatch must be rejected")
	}

	// Valid APK with matching modavd-manifest.json entry is accepted even if different from fallback (future release).
	installerXFallbackSHA256 = origFallback
	writeManifest(map[string]installerXManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(apkBytes)), SHA256: apkSHA},
	})
	info, ok = m.installerXPayload()
	if !ok || info.APKSHA != apkSHA {
		t.Fatalf("matching manifest entry should be accepted: %+v ok=%v", info, ok)
	}

	// Matching manifest entry still rejects wrong package name or versionCode 0.
	badPkgBytes := writeMinimalAPK(t, r.InstallerAPK(), "com.example.other", 10)
	badPkgSum := sha256.Sum256(badPkgBytes)
	writeManifest(map[string]installerXManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(badPkgBytes)), SHA256: hex.EncodeToString(badPkgSum[:])},
	})
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("wrong package name must be rejected")
	}

	zeroVerBytes := writeMinimalAPK(t, r.InstallerAPK(), root.InstallerPackage, 0)
	zeroVerSum := sha256.Sum256(zeroVerBytes)
	writeManifest(map[string]installerXManifestFile{
		"components/" + root.InstallerAPKName: {Size: int64(len(zeroVerBytes)), SHA256: hex.EncodeToString(zeroVerSum[:])},
	})
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("zero versionCode must be rejected")
	}

	// Corrupt manifest must be rejected even if APK matches pinned hash.
	writeMinimalAPK(t, r.InstallerAPK(), root.InstallerPackage, 2609)
	installerXFallbackSHA256 = apkSHA
	if err := os.WriteFile(r.ManifestPath(), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.installerXPayload(); ok {
		t.Fatal("corrupt manifest must be rejected")
	}

	if got := parseInstallerXResult("copying...\nRESULT installed\n"); got != "installed" {
		t.Fatalf("parseInstallerXResult = %q", got)
	}
	if strings.Contains(installerXProbeScript, "'") {
		t.Fatalf("installerXProbeScript must not contain single quotes: %s", installerXProbeScript)
	}
	if !strings.Contains(installerXProbeScript, "GooglePackageInstaller/*.apk") || !strings.Contains(installerXProbeScript, "PackageInstaller/*.apk") {
		t.Fatalf("installerXProbeScript must check stock .apk files, not bare directories: %s", installerXProbeScript)
	}
}

// installerx.sh postboot says "LAUNCHER failed <why>" when it could not hide InstallerX's desktop icon
// (ModAVD/ModAVD#331); "LAUNCHER hidden", or no line at all, is no failure.
func TestInstallerXLauncherFailure(t *testing.T) {
	for out, want := range map[string]string{
		"LAUNCHER failed Error: java.lang.SecurityException: Shell cannot change component state\r\nRESULT marked\r\n": "Error: java.lang.SecurityException: Shell cannot change component state",
		"LAUNCHER failed\nRESULT ok\n": "",
	} {
		if why, failed := installerXLauncherFailure(out); !failed || why != want {
			t.Errorf("%q: %q %v", out, why, failed)
		}
	}
	for _, out := range []string{"LAUNCHER hidden\nRESULT ok\n", "RESULT absent\n", ""} {
		if why, failed := installerXLauncherFailure(out); failed {
			t.Errorf("%q: failure %q", out, why)
		}
	}
}
