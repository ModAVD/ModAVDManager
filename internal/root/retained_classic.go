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
// rewrite. A copy, restore, or unstable FAT/exFAT file ID falls back to hashing
// only the affected core files. Version reads never rewrite an installed receipt:
// the next fully verified update records the new identities when it commits.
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
		if !RetainableClassicPath(rel) {
			return false
		}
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
		sum, _ := entry.Obj().Get("sha256").Str()
		if entry.Kind() != jsonord.Object || size <= 0 || identity == "" || !validRetainedSHA(sum) ||
			!matchRetainedCore(sdk, rel[len(retainedSDKPrefix):], size, identity, sum) {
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

func validRetainedSHA(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func matchRetainedCore(sdk, rel string, size int64, identity, sum string) bool {
	f, info, ok := openRetainedRegular(sdk, rel)
	if !ok {
		return false
	}
	defer f.Close()
	if info.Size() != size {
		return false
	}
	if id := retainedFileIdentity(f); id != "" && id == identity {
		return true
	}

	// Read from that same checked handle. Even concurrent growth must not let
	// a version query read past the original confirmed size.
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, size))
	if err != nil || n != size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), sum) {
		return false
	}
	after, err := f.Stat()
	return err == nil && after.Size() == size
}

func openRetainedRegular(dir, rel string) (*os.File, os.FileInfo, bool) {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, nil, false
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		dir = filepath.Join(dir, part)
		fi, err = os.Lstat(dir)
		if err != nil || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return nil, nil, false
		}
		if i == len(parts)-1 {
			if !fi.Mode().IsRegular() {
				return nil, nil, false
			}
			f, err := OpenShared(dir)
			if err != nil {
				return nil, nil, false
			}
			opened, err := f.Stat()
			if err != nil || !os.SameFile(fi, opened) {
				f.Close()
				return nil, nil, false
			}
			return f, opened, true
		}
		if !fi.IsDir() {
			return nil, nil, false
		}
	}
	return nil, nil, false
}
