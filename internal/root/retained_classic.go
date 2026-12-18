package root

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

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

type retainedSnapshot struct {
	meta  string // bound official manifest hash + receipt hash
	files []os.FileInfo
}

var retainedSnapshots sync.Map // SDK path -> last successfully verified snapshot

// VerifyRetainedClassic verifies the local transaction receipt against the
// exact package manifest in use and the actual retained file set. It neither
// trusts mere receipt existence nor treats its contents as publisher entries.
// The manifest may live in the already-verified package while testing a staged
// SDK, or in the installed root when reading a completed transaction.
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
	published := sha256.Sum256(publisher)
	data, err := jsonord.Parse(marker)
	if err != nil || data.Kind() != jsonord.Object {
		return false
	}
	m := data.Obj()
	schema, _ := m.Get("schema").Int()
	kind, _ := m.Get("kind").Str()
	tied, _ := m.Get("installed_manifest_sha256").Str()
	if schema != 1 || kind != "retained-classic" || tied != hex.EncodeToString(published[:]) {
		return false
	}
	build, ok := ManifestEmuBuild(m.Get("build"))
	if !ok || build != classicBuild {
		return false
	}
	sourceVersion, _ := m.Get("version").Str()
	if _, _, _, ok := ParseVersion(sourceVersion); !ok {
		return false
	}
	files := m.Get("files")
	if files.Kind() != jsonord.Object || files.Obj().Len() > len(retainedClassicAllowed) {
		return false
	}
	for _, rel := range retainedClassicCore {
		entry := files.Obj().Get(rel)
		size, _ := entry.Obj().Get("size").Int()
		if entry.Kind() != jsonord.Object || size <= 0 {
			return false
		}
	}
	names := files.Obj().Keys()
	sort.Strings(names)
	snap := retainedSnapshot{meta: fmt.Sprintf("%x/%x", published, sha256.Sum256(marker)), files: make([]os.FileInfo, len(names))}
	paths := make([]string, len(names))
	hashes := make([]string, len(names))
	for i, rel := range names {
		if !retainedClassicAllowed[rel] {
			return false
		}
		spec := files.Obj().Get(rel)
		size, sizeOK := spec.Obj().Get("size").Int()
		sum, sumOK := spec.Obj().Get("sha256").Str()
		parsed, parseErr := hex.DecodeString(sum)
		if spec.Kind() != jsonord.Object || !sizeOK || size < 0 || !sumOK || parseErr != nil || len(parsed) != sha256.Size {
			return false
		}
		p, info, ok := retainedRegularPath(sdk, strings.TrimPrefix(rel, retainedSDKPrefix))
		if !ok || info.Size() != size {
			return false
		}
		snap.files[i], paths[i], hashes[i] = info, p, strings.ToLower(sum)
	}
	key := strings.ToLower(filepath.Clean(sdk))
	if value, ok := retainedSnapshots.Load(key); ok {
		prior := value.(retainedSnapshot)
		if prior.meta == snap.meta && len(prior.files) == len(snap.files) {
			same := true
			for i, fi := range snap.files {
				old := prior.files[i]
				if old.Size() != fi.Size() || !old.ModTime().Equal(fi.ModTime()) || !os.SameFile(old, fi) {
					same = false
					break
				}
			}
			if same {
				return true
			}
		}
	}
	for i, p := range paths {
		got, err := fileSHA256(p)
		if err != nil || got != hashes[i] {
			return false
		}
	}
	retainedSnapshots.Store(key, snap)
	return true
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
