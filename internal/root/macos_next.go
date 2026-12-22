package root

import (
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Keep the selected image independent of the historical SDK constants
// referenced by offline component cleanup.
const (
	MacOSNextImageName = "系统镜像 Android 17 Google Play arm64-v8a"
	MacOSNextImageDir  = "system-images/android-37.0/google_apis_playstore/arm64-v8a"
)

const (
	MacOSNextProgramAdvice = "请从已校验的本机归档恢复 engine-next 目录中的 macOS ARM64 Next 37.1.11"
	MacOSSDKToolsAdvice    = "请从已校验的本机归档恢复 emulator 目录中的 macOS ARM64 SDK 工具 37.3.10"
	macOSFetchAdvice       = "请运行 tools/modavd components fetch --engine next，核对 Google 许可后补齐缺少的 adb 或 Android 17 Google Play arm64-v8a 镜像"
)

func macOSMissingAdvice(missing []string) string {
	var actions []string
	if slices.Contains(missing, "Android Emulator Preview "+StockPreviewVersion) {
		actions = append(actions, MacOSNextProgramAdvice)
	}
	if slices.Contains(missing, "Android Emulator SDK 37.3.10") || slices.Contains(missing, EmulatorName) {
		actions = append(actions, MacOSSDKToolsAdvice)
	}
	if slices.Contains(missing, PlatformToolsName) || slices.Contains(missing, MacOSNextImageName) {
		actions = append(actions, macOSFetchAdvice)
	}
	return strings.Join(actions, "；")
}

// DarwinNextImage describes the one verified Google Play ARM64 archive.
// The catalog and SDK Manager XML say 8. Both properties files say 7.
// Keep the original bytes. Never infer a general revision offset.
func DarwinNextImage() SDKComponent {
	files := append(systemImageFiles(), "encryptionkey.img", "source.properties", "build.prop")
	return SDKComponent{
		ID: "system-image", Name: MacOSNextImageName, FetchName: MacOSNextImageName,
		Target: MacOSNextImageDir, StatusFiles: files, KeyFiles: files,
		Version: "7", CatalogueRevision: "8", StrictRevision: true,
		URL:  "sys-img/google_apis_playstore/arm64-v8a-37.0_r08.zip",
		Size: 2166618231, ExtractedBytes: 2782982037, ArchiveRoot: "arm64-v8a",
		SHA1:      "ac251e27178d78cffb0b7ee577d79643491a89a6",
		SHA256:    "6c671df4611aef040600cf929fee56dc6306ce44a6b94183f845d66437faf859",
		LicenseID: "android-sdk-arm-dbt-license", LicenseManifest: "sys-img/google_apis_playstore/sys-img2-3.xml",
		LicenseSHA256: "0682da42e0ca119ce29503c265587f8ae17277094f9262b54c1d2bb99557c6f5",
		RequiredProperties: map[string]string{
			"SystemImage.Abi": "arm64-v8a", "SystemImage.TagId": "google_apis_playstore",
			"AndroidVersion.ApiLevel": "37.0", "AndroidVersion.ExtensionLevel": "22",
			"AndroidVersion.IsBaseSdk": "true", "Pkg.Dependencies": "emulator#37.2.11",
		},
		KeyHashes: map[string]string{
			"source.properties": "11d49660e8e74661ed0b3164f5141308f7f947d6de037d7f5ca7fc428c825133",
			"kernel-ranchu":     "046b3ff07270585b31ecefe5fd43609508f5832694e87ab75f5f3634981aee63",
			"ramdisk.img":       "9eced8a9635d0a409a7bd0c7d1ce2e6ecc0279bd682a769da39f639e70347ac6",
			"system.img":        "100c7c250f13ada323dc03473095d5ce88bedf885ead84a8acf849ad49c4b0d5",
			"vendor.img":        "20004e9767b84e998fe2a04926cc06d1f6c146797cf99c54d48fe02e80998299",
			"encryptionkey.img": "522bd0b6a2c92e37de465059bb9487bb9597a9aae032b469a8ebe0b38146d8c3",
			"build.prop":        "bfef508ea612ed85f4362e71334bce1b91920d5d9ccb7ec32de5b327c5c85e01",
		},
	}
}

func (c SDKComponent) matchesDarwinImage(dir string) bool {
	p := DarwinNextImage()
	if c.ID != p.ID || c.Target != p.Target || c.URL != p.URL || c.Size != p.Size ||
		c.SHA256 != p.SHA256 || c.SHA1 != p.SHA1 || c.CatalogueRevision != p.CatalogueRevision ||
		c.Version != p.Version || !matchesProgramFile(filepath.Join(dir, EngineProps), p.KeyHashes[EngineProps]) {
		return false
	}
	// The archive has no package.xml. SDK Manager may add a document whose
	// formatting and namespace prefixes vary between versions.
	return matchesDarwinPackage(filepath.Join(dir, "package.xml"), p.CatalogueRevision)
}

func matchesDarwinPackage(path, revision string) bool {
	const limit = 1 << 20
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return false
	}
	var repo struct {
		XMLName  xml.Name `xml:"repository"`
		Packages []struct {
			Path     string `xml:"path,attr"`
			Revision []struct {
				Major   []string `xml:"major"`
				Minor   []int    `xml:"minor"`
				Micro   []int    `xml:"micro"`
				Preview []int    `xml:"preview"`
			} `xml:"revision"`
		} `xml:"localPackage"`
	}
	r := &io.LimitedReader{R: f, N: limit + 1}
	dec := xml.NewDecoder(r)
	if dec.Decode(&repo) != nil || dec.Decode(new(any)) != io.EOF || r.N == 0 || len(repo.Packages) != 1 {
		return false
	}
	p := repo.Packages[0]
	if p.Path != "system-images;android-37.0;google_apis_playstore;arm64-v8a" || len(p.Revision) != 1 {
		return false
	}
	v := p.Revision[0]
	zero := func(n []int) bool { return len(n) == 0 || len(n) == 1 && n[0] == 0 }
	return len(v.Major) == 1 && v.Major[0] == revision && zero(v.Minor) && zero(v.Micro) && zero(v.Preview)
}

func darwinProgramFiles(dir string) bool {
	return matchesProgramFile(filepath.Join(dir, EngineProps), "36a88f875cc78cad1457e7a15ad5e80a1fefc31e9e004566e5186c4dfaf88493") &&
		matchesProgramFile(filepath.Join(dir, "emulator"), "026aed2c98f461e0fcf867d36274da42776a8411b426d5f4a34a28293bd04c80") &&
		matchesProgramFile(filepath.Join(dir, "emulator-check"), "6c71a37c6f793b3f93ecd2531fea250dc9ff666029e47b0438b36635eeb9036f") &&
		matchesProgramFile(filepath.Join(dir, "bin", "qemu-system-aarch64"), "db7aa36aae4918a13477e84dfa68dcf0bfd8ba71d85b885e3a81a4244e3f1aa9")
}

func darwinSDKTools(dir string) bool {
	return matchesProgramFile(filepath.Join(dir, EngineProps), "399a3ad857aa3ba1d2983745f82d6c438221481c220c3bba0aec577adb313a03") &&
		matchesProgramFile(filepath.Join(dir, "qemu-img"), "ca96f331a7ff5cf164cf96f6ec388397073685541856706cfd4595b65a6957db")
}

// DarwinPlatform supplies explicit Apple Silicon facts for assembly and cross-host tests.
func DarwinPlatform() Platform {
	return Platform{
		Emulator: "emulator", ADB: "adb", QEMU: "qemu-system-aarch64", QEMUHeadless: "qemu-system-aarch64-headless", QemuDir: "darwin-aarch64",
		PackageSuffix: "macos-arm64", MirrorOS: "macos", MirrorArch: "arm64",
		GuestABI: "arm64-v8a", GuestArch: "arm64", TargetAPI: "android-37.0",
		SystemImageDir: MacOSNextImageDir, SystemImageName: MacOSNextImageName,
	}
}
