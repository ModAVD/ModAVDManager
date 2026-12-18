package root

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/jsonord"
)

const RetainedClassicFile = ".modavd-retained-classic.json"
const retainedSDKPrefix = "sdk/emulator/"

//go:embed retained_classic_paths.txt
var retainedClassicPaths string

var retainedClassicAllowed = func() map[string]bool {
	paths := map[string]bool{}
	for _, rel := range strings.Split(retainedClassicPaths, "\n") {
		if rel = strings.TrimSpace(rel); rel != "" && !strings.HasPrefix(rel, "#") {
			paths[retainedSDKPrefix+rel] = true
		}
	}
	return paths
}()

// RetainableClassicPath identifies one member of the reviewed Windows Classic inventory.
func RetainableClassicPath(rel string) bool { return retainedClassicAllowed[strings.ToLower(rel)] }

var retainedClassicCore = []string{
	"sdk/emulator/emulator.exe",
	"sdk/emulator/source.properties",
	"sdk/emulator/qemu/windows-x86_64/qemu-system-x86_64.exe",
	"sdk/emulator/qemu/windows-x86_64/qemu-system-x86_64-headless.exe",
}

// ClassicRetentionCore reports the four small metadata checks used to
// identify a transactionally retained Classic set for version selection.
func ClassicRetentionCore(rel string) bool {
	for _, name := range retainedClassicCore {
		if strings.EqualFold(name, rel) {
			return true
		}
	}
	return false
}

// VerifyRetainedClassic is a cheap integrity check for display/version
// selection, not an authorization or payload security check. There is no
// cross-process cache; names, sizes and file IDs do not detect an in-place
// rewrite. FAT/exFAT file IDs might not survive even a rename; without matching
// stable identities we conservatively fall back instead of certifying the set.
// The update transaction still verifies every retained file's SHA-256.
func VerifyRetainedClassic(sdk, manifest string, classicBuild EmuBuild) bool {
	if !CurrentPlatform().Windows() || classicBuild.IsZero() {
		return false
	}
	marker, ok := readSmallRetainedFile(filepath.Join(sdk, RetainedClassicFile), 256<<10)
	if !ok {
		return false
	}
	publisher, ok := readSmallRetainedFile(manifest, 8<<20)
	if !ok {
		return false
	}
	data, err := jsonord.Parse(marker)
	if err != nil || data.Kind() != jsonord.Object {
		return false
	}
	m := data.Obj()
	schema, _ := m.Get("schema").Int()
	kind, _ := m.Get("kind").Str()
	tied, _ := m.Get("installed_manifest_sha256").Str()
	published := sha256.Sum256(publisher)
	if schema != 1 || kind != "retained-classic" || tied != hex.EncodeToString(published[:]) {
		return false
	}
	build, ok := ManifestEmuBuild(m.Get("build"))
	if !ok || build != classicBuild {
		return false
	}
	files := m.Get("files")
	if files.Kind() != jsonord.Object || files.Obj().Len() > len(retainedClassicAllowed) {
		return false
	}
	coreSeen := make(map[string]bool, len(retainedClassicCore))
	for _, rel := range files.Obj().Keys() {
		if !ClassicRetentionCore(rel) {
			continue
		}
		key := strings.ToLower(rel)
		if coreSeen[key] {
			return false
		}
		coreSeen[key] = true
		entry := files.Obj().Get(rel)
		size, _ := entry.Obj().Get("size").Int()
		identity, _ := entry.Obj().Get("identity").Str()
		if entry.Kind() != jsonord.Object || size <= 0 || identity == "" {
			return false
		}
		p, info, ok := retainedRegularPath(sdk, rel[len(retainedSDKPrefix):])
		if !ok || info.Size() != size || RetainedFileIdentity(p) != identity {
			return false
		}
	}
	return len(coreSeen) == len(retainedClassicCore)
}

func readSmallRetainedFile(path string, cap int64) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > cap {
		return nil, false
	}
	f, err := OpenShared(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, cap+1))
	return data, err == nil && int64(len(data)) == info.Size()
}

func retainedRegularPath(dir, rel string) (string, os.FileInfo, bool) {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return "", nil, false
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		dir = filepath.Join(dir, part)
		fi, err = os.Lstat(dir)
		if err != nil || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return "", nil, false
		}
		if i == len(parts)-1 {
			if !fi.Mode().IsRegular() {
				return "", nil, false
			}
			f, openErr := OpenShared(dir)
			if openErr != nil {
				return "", nil, false
			}
			opened, statErr := f.Stat()
			f.Close()
			return dir, opened, statErr == nil && os.SameFile(fi, opened)
		}
		if !fi.IsDir() {
			return "", nil, false
		}
	}
	return "", nil, false
}
