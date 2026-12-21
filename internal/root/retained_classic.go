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

// UpdateLockPath is the lock shared by package transactions and the optional
// idle-only update of an already authenticated local receipt's file IDs.
func UpdateLockPath(dir string) string { return filepath.Join(dir, ".update", "modavd.lock") }

type retainedCoreFile struct {
	rel, id, digest string
	size            int64
	mtime           int64
}

type retainedProof struct {
	receipt    *jsonord.Value
	raw        []byte
	publisher  [sha256.Size]byte
	core       []retainedCoreFile
	refreshIDs bool
}

// VerifyRetainedClassic verifies the receipt without writing (also used for a
// staged candidate). The ID fast path is not a payload authorization check;
// actual installation always verifies full hashes.
func VerifyRetainedClassic(sdk, manifest string, classicBuild EmuBuild) bool {
	_, ok := verifyRetainedClassic(sdk, manifest, classicBuild)
	return ok
}

func verifyRetainedClassic(sdk, manifest string, classicBuild EmuBuild) (retainedProof, bool) {
	var proof retainedProof
	if !CurrentPlatform().Windows() || classicBuild.IsZero() {
		return proof, false
	}
	marker, ok := readSmallRetainedFile(filepath.Join(sdk, RetainedClassicFile), 256<<10)
	if !ok {
		return proof, false
	}
	publisher, ok := readSmallRetainedFile(manifest, 8<<20)
	if !ok {
		return proof, false
	}
	data, err := jsonord.Parse(marker)
	if err != nil || data.Kind() != jsonord.Object {
		return proof, false
	}
	m := data.Obj()
	schema, _ := m.Get("schema").Int()
	kind, _ := m.Get("kind").Str()
	tied, _ := m.Get("installed_manifest_sha256").Str()
	published := sha256.Sum256(publisher)
	if schema != 1 || kind != "retained-classic" || tied != hex.EncodeToString(published[:]) {
		return proof, false
	}
	build, ok := ManifestEmuBuild(m.Get("build"))
	if !ok || build != classicBuild {
		return proof, false
	}
	files := m.Get("files")
	if files.Kind() != jsonord.Object || files.Obj().Len() > len(retainedClassicAllowed) {
		return proof, false
	}
	coreSeen := make(map[string]bool, len(retainedClassicCore))
	mismatch := false
	for _, rel := range files.Obj().Keys() {
		if !RetainableClassicPath(rel) {
			return proof, false
		}
		if !ClassicRetentionCore(rel) {
			continue
		}
		key := strings.ToLower(rel)
		if coreSeen[key] {
			return proof, false
		}
		coreSeen[key] = true
		entry := files.Obj().Get(rel)
		size, _ := entry.Obj().Get("size").Int()
		identity, _ := entry.Obj().Get("identity").Str()
		sum, _ := entry.Obj().Get("sha256").Str()
		if entry.Kind() != jsonord.Object || size <= 0 || identity == "" || !validRetainedSHA(sum) {
			return proof, false
		}
		f, info, ok := openRetainedRegular(sdk, rel[len(retainedSDKPrefix):])
		if !ok {
			return proof, false
		}
		id := retainedFileIdentity(f)
		f.Close()
		if info.Size() != size {
			return proof, false
		}
		mismatch = mismatch || id == "" || id != identity
		proof.core = append(proof.core, retainedCoreFile{rel: rel, size: size, id: id, digest: sum})
	}
	if len(coreSeen) != len(retainedClassicCore) {
		return proof, false
	}
	if mismatch {
		// If we might refresh a receipt, prove *all four* contents, even if
		// some of those files still have the original identity.
		proof.refreshIDs = true
		for i := range proof.core {
			file := &proof.core[i]
			if !hashRetainedCore(sdk, file) {
				return proof, false
			}
			proof.refreshIDs = proof.refreshIDs && file.id != ""
		}
	}
	proof.raw, proof.publisher, proof.receipt = marker, published, data
	return proof, true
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

func hashRetainedCore(sdk string, file *retainedCoreFile) bool {
	f, info, ok := openRetainedRegular(sdk, file.rel[len(retainedSDKPrefix):])
	if !ok {
		return false
	}
	defer f.Close()
	if info.Size() != file.size {
		return false
	}
	file.id = retainedFileIdentity(f)
	file.mtime = info.ModTime().UnixNano()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, file.size))
	if err != nil || n != file.size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), file.digest) {
		return false
	}
	after, err := f.Stat()
	return err == nil && after.Size() == file.size && after.ModTime().UnixNano() == file.mtime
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
