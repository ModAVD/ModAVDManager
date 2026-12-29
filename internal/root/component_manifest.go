package root

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"modavd/internal/jsonord"
)

var componentVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// ComponentManifestFile describes the exact package-relative file declared by a component.
type ComponentManifestFile struct {
	Size   int64
	SHA256 string
}

// PackagedComponent identifies a component distributed with this ModAVD root.
type PackagedComponent struct {
	Version     string
	VersionCode int64
	Files       map[string]ComponentManifestFile
}

func (r *Root) readPackageManifest() (*jsonord.Obj, error) {
	data, err := ReadFileShared(r.ManifestPath())
	if err != nil {
		return nil, err
	}
	v, err := jsonord.Parse(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF")))
	if err != nil {
		return nil, err
	}
	if o := v.Obj(); o != nil {
		return o, nil
	}
	return nil, fmt.Errorf("%s is not an object", ManifestFile)
}

// ErrComponentAbsent distinguishes a package without a component from a broken declaration.
var ErrComponentAbsent = errors.New("component not listed")

// PackagedComponent reads the package's component table, never another root or a
// built-in fallback. Callers constrain the declared file names to their own layout.
func (r *Root) PackagedComponent(name string) (PackagedComponent, error) {
	o, err := r.readPackageManifest()
	if err != nil {
		return PackagedComponent{}, fmt.Errorf("read %s: %w", ManifestFile, err)
	}
	components := o.Get("components").Obj()
	if !o.Has("components") || (components != nil && !components.Has(name)) {
		return PackagedComponent{}, fmt.Errorf("%s: %w: %s", ManifestFile, ErrComponentAbsent, name)
	}
	entry := components.Get(name).Obj()
	version, _ := entry.Get("version").Str()
	files := entry.Get("files").Obj()
	if !componentVersion.MatchString(version) || len(files.Keys()) == 0 {
		return PackagedComponent{}, fmt.Errorf("%s: missing or invalid components.%s", ManifestFile, name)
	}
	code, _ := entry.Get("version_code").Int()
	c := PackagedComponent{Version: version, VersionCode: code, Files: make(map[string]ComponentManifestFile)}
	for _, file := range files.Keys() {
		f := files.Get(file).Obj()
		size, _ := f.Get("size").Int()
		sha, _ := f.Get("sha256").Str()
		if _, err := hex.DecodeString(sha); size <= 0 || len(sha) != 64 || sha != strings.ToLower(sha) || err != nil {
			return PackagedComponent{}, fmt.Errorf("%s: invalid file metadata in components.%s", ManifestFile, name)
		}
		c.Files[file] = ComponentManifestFile{Size: size, SHA256: sha}
	}
	return c, nil
}

// PackagedLauncher describes the only launcher APK the manifest permits.
type PackagedLauncher struct {
	Version, Path string
	VersionCode   int64
	ComponentManifestFile
}

func (r *Root) PackagedLauncher() (PackagedLauncher, error) {
	c, err := r.PackagedComponent("launcher")
	if err != nil {
		return PackagedLauncher{}, err
	}
	rel := fmt.Sprintf("%s/%s_%d.apk", ComponentsDir, LauncherPackage, c.VersionCode)
	f, ok := c.Files[rel]
	if c.VersionCode <= 0 || c.VersionCode > 2100000000 || !ok {
		return PackagedLauncher{}, fmt.Errorf("%s: launcher APK or version_code missing or invalid", ManifestFile)
	}
	return PackagedLauncher{c.Version, filepath.Join(r.Dir, filepath.FromSlash(rel)), c.VersionCode, f}, nil
}

// Verify checks the packaged APK before passing it on to the guest.
func (l PackagedLauncher) Verify() error {
	st, err := os.Lstat(l.Path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() != l.Size {
		return fmt.Errorf("launcher APK has an unexpected file type or size")
	}
	sum, err := fileSHA256(l.Path)
	if err != nil {
		return err
	}
	if sum != l.SHA256 {
		return fmt.Errorf("launcher APK SHA-256 does not match the package manifest")
	}
	return nil
}

func (r *Root) launcherStatus() ComponentStatus {
	s := ComponentStatus{ID: "launcher", Name: LauncherName, Optional: true}
	if l, err := r.PackagedLauncher(); err == nil {
		s.Version, s.Installed = l.Version, l.Verify() == nil
	}
	return s
}
