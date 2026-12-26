package root

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

func TestDarwinNextImageIdentity(t *testing.T) {
	dir := t.TempDir()
	props := filepath.Join(dir, EngineProps)
	c := DarwinNextImage()
	putFile(t, props, testutil.Play37Properties)
	if c.CatalogueRevision != "8" || c.Version != "7" || !c.MetadataMatches(dir) || c.Present(dir) {
		t.Fatal("expected original r08 properties without package.xml but no installed image")
	}
	for _, mutate := range []func(*SDKComponent){
		func(c *SDKComponent) { c.CatalogueRevision = "9" },
		func(c *SDKComponent) { c.Version = "8" },
		func(c *SDKComponent) { c.URL = strings.Replace(c.URL, "r08", "r09", 1) },
		func(c *SDKComponent) { c.SHA256 = strings.Repeat("0", 64) },
		func(c *SDKComponent) { c.Target = "system-images/android-37.0/google_apis/arm64-v8a" },
	} {
		other := c
		mutate(&other)
		if other.MetadataMatches(dir) {
			t.Fatal("accepted unrelated catalogue entry")
		}
	}
	for _, invalid := range []string{
		"Pkg.Revision=8", "AndroidVersion.ApiLevel=37", "AndroidVersion.ExtensionLevel=21",
		"SystemImage.TagId=google_apis", "SystemImage.Abi=x86_64", "Pkg.Dependencies=emulator#37.1.11",
	} {
		prefix, _, _ := strings.Cut(invalid, "=")
		lines := strings.Split(testutil.Play37Properties, "\n")
		for i, line := range lines {
			if strings.HasPrefix(line, prefix+"=") {
				lines[i] = invalid
			}
		}
		putFile(t, props, strings.Join(lines, "\n"))
		if c.MetadataMatches(dir) {
			t.Fatal(invalid)
		}
	}
	putFile(t, props, testutil.Play37Properties+"Pkg.Revision=7\n")
	if c.MetadataMatches(dir) {
		t.Fatal("duplicate revision")
	}
	putFile(t, props, testutil.Play37Properties)
	putFile(t, filepath.Join(dir, "package.xml"), "<revision><major>8</major></revision>")
	if c.MetadataMatches(dir) {
		t.Fatal("accepted unverified SDK Manager XML")
	}
}

func TestMacDigestCacheDetectsChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source")
	putFile(t, path, "one")
	info, err := os.Stat(path)
	if err != nil || !matchesProgramFile(path, hash("one")) {
		t.Fatal(err)
	}
	putFile(t, path, "two")
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if matchesProgramFile(path, hash("one")) || !matchesProgramFile(path, hash("two")) {
		t.Fatal("accepted a changed file of the same length and mtime")
	}
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".moved", path); err != nil {
		return
	}
	if matchesProgramFile(path, hash("two")) {
		t.Fatal("followed symlink")
	}
}

func TestMacOSComponentAdvice(t *testing.T) {
	const next = "Android Emulator Preview " + StockPreviewVersion
	const sdk = "Android Emulator SDK 37.3.10"
	for _, tc := range []struct {
		missing []string
		want    string
	}{
		{[]string{next}, MacOSNextProgramAdvice},
		{[]string{sdk}, MacOSSDKToolsAdvice},
		{[]string{PlatformToolsName}, macOSFetchAdvice},
		{[]string{MacOSNextImageName}, macOSFetchAdvice},
		{[]string{sdk, PlatformToolsName, MacOSNextImageName}, MacOSSDKToolsAdvice + "；" + macOSFetchAdvice},
		{[]string{sdk, next}, MacOSNextProgramAdvice + "；" + MacOSSDKToolsAdvice},
	} {
		if got := macOSMissingAdvice(tc.missing); got != tc.want || strings.Contains(got, ".exe") {
			t.Fatalf("missing %v, advice %q, want %q", tc.missing, got, tc.want)
		}
	}
}

func TestDarwinImageStatusIsNotLaunchVerification(t *testing.T) {
	c := DarwinNextImage()
	dir := t.TempDir()
	for _, name := range c.StatusFiles {
		putFile(t, filepath.Join(dir, name), "placeholder")
	}
	putFile(t, filepath.Join(dir, EngineProps), testutil.Play37Properties)
	if !c.Present(dir) || c.Complete(dir) {
		t.Fatal("polling should recognize metadata but launch must reject changed content")
	}
	putFile(t, filepath.Join(dir, "package.xml"), "invalid")
	if c.Present(dir) {
		t.Fatal("unexpected SDK metadata")
	}
}

func TestDarwinPackageMetadata(t *testing.T) {
	dir := t.TempDir()
	putFile(t, filepath.Join(dir, EngineProps), testutil.Play37Properties)
	path := filepath.Join(dir, "package.xml")
	c := DarwinNextImage()
	const doc = `<sdk:repository xmlns:sdk="urn:android">
    <localPackage path="system-images;android-37.0;google_apis_playstore;arm64-v8a">
      <revision><major>8</major><minor>0</minor></revision>
      <display-name>Google Play ARM 64</display-name>
    </localPackage></sdk:repository>`
	putFile(t, path, doc)
	if !c.MetadataMatches(dir) {
		t.Fatal("reformatted package with correct path and catalogue revision")
	}
	for _, invalid := range []string{
		strings.Replace(doc, "google_apis_playstore", "google_apis", 1),
		strings.Replace(doc, "arm64-v8a", "x86_64", 1),
		strings.Replace(doc, ">8<", ">7<", 1),
		strings.Replace(doc, ">0<", ">1<", 1),
		strings.Replace(doc, "<major>", "<major>8</major><major>", 1),
		strings.Replace(doc, "<revision>", "<revision><preview>1</preview>", 1),
		strings.Replace(doc, "</localPackage>", "</localPackage><localPackage/>", 1),
		doc + doc, doc + "<", strings.Repeat(" ", 1<<20) + doc,
	} {
		putFile(t, path, invalid)
		if c.MetadataMatches(dir) {
			t.Error("accepted invalid package metadata")
		}
	}
	other := filepath.Join(dir, "copy.xml")
	putFile(t, other, doc)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if os.Symlink(other, path) == nil && c.MetadataMatches(dir) {
		t.Fatal("followed linked package metadata")
	}
}

func TestMacSDKRequiresArm64(t *testing.T) {
	p := DarwinPlatform()
	if p.SDKEngine() != NextEngineName {
		t.Fatal("missing ARM64 SDK")
	}
	p.MirrorArch = "x64"
	if p.SDKEngine() == NextEngineName {
		t.Fatal("selected ARM64 SDK on Intel")
	}
}
