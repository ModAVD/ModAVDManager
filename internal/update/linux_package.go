package update

// The full package of Linux x64, ModAVD-X.Y.Z-linux-x64.tar.gz: everything under the folder ModAVD-X.Y.Z-linux-x64/, and
// modavd-manifest.json lists its files. It carries no SDK and no engine: those, the instances and the settings are the
// user's, so an update touches only what the installed and the new manifest list. The logic is the same on every
// computer, and so are its tests; exchange_linux.go has the few calls that only Linux has.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"modavd/internal/errs"
	"modavd/internal/root"
)

const (
	linuxPackageSuffix = "linux-x64"
	linuxManagerFile   = "modavd-gui"
	linuxFlutterFile   = "ui/flutter/modavd_fluent"

	maxLinuxManifest = 4 << 20
	maxLinuxEntries  = 50000
	maxLinuxFile     = 1 << 30
	maxLinuxUnpacked = 4 << 30
	// linuxSpaceMargin is left free on the drive while the package is unpacked.
	linuxSpaceMargin = 64 << 20
)

// ManagerInstallsPackage: on p the full package is a .tar.gz that the manager itself puts in place (LinuxUpdate).
// `modavd update` only looks there.
func ManagerInstallsPackage(p root.Platform) bool { return p.Linux() }

// linuxPackages: this computer updates the Linux package. A variable for the tests, which run on every computer.
var linuxPackages = ManagerInstallsPackage(root.CurrentPlatform())

// linuxPrograms must be executable where the package has them. The first two are in every package.
var linuxPrograms = []string{"modavd", linuxManagerFile, "install-desktop.sh", linuxFlutterFile, "ui/fishtank/fishtank"}

// linuxUserData are the names in a root that never belong to a package, whatever a manifest says. So does every name
// that begins with a dot (.update and the updater's own folders).
var linuxUserData = []string{"sdk", "avd", "downloads", "logs", "runtime", "shader-cache", "guest-patches", "app-icons",
	"instances", "mas-avd.json", "modavd.toml"}

var linuxLibraryName = regexp.MustCompile(`^[a-zA-Z0-9_+-]+\.so(\.[0-9]+)*$`)

// linuxFile is one entry of the manifest: a file with its size and digest, or a link to a library next to it.
type linuxFile struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Link   string `json:"link"`
}

type linuxManifest struct {
	Version  string               `json:"version"`
	Platform string               `json:"platform"`
	Files    map[string]linuxFile `json:"files"`

	version Version
	digest  string // SHA-256 of the manifest file
}

// linuxPackagePath: name may be a file of a package.
func linuxPackagePath(name string) bool {
	if !fs.ValidPath(name) || name == "." || len(name) > 1024 || strings.ContainsAny(name, `\:`) ||
		strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || r == unicode.ReplacementChar }) {
		return false
	}
	first, rest, _ := strings.Cut(strings.ToLower(name), "/")
	return first[0] != '.' && !slices.Contains(linuxUserData, first) && (first != "ui" || rest != "")
}

// linuxUnit is what one step of the swap moves: a file or folder at the top of the root, one level deeper in ui, where
// other front ends may live next to the package's.
func linuxUnit(name string) string {
	parts := strings.SplitN(name, "/", 3)
	if parts[0] == "ui" {
		return "ui/" + parts[1]
	}
	return parts[0]
}

// units are the package's, the manifest among them and the manager last: it is the program that starts next.
func (m *linuxManifest) units() []string { return linuxUnits(m) }

func linuxUnits(manifests ...*linuxManifest) []string {
	seen := map[string]bool{manifestName: true}
	for _, m := range manifests {
		for name := range m.Files {
			seen[linuxUnit(name)] = true
		}
	}
	delete(seen, linuxManagerFile)
	var out []string
	for name := range seen {
		out = append(out, name)
	}
	slices.Sort(out)
	return append(out, linuxManagerFile)
}

func isRealDir(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.IsDir()
}

// readLinuxManifest reads and checks dir's manifest. It does not look at the files themselves (verifyLinuxPackage).
func readLinuxManifest(dir string) (*linuxManifest, error) {
	name := filepath.Join(dir, manifestName)
	st, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxLinuxManifest {
		return nil, packageError("整包清单不是普通文件，或者太大")
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	m := &linuxManifest{digest: hashBytes(raw)}
	if json.Unmarshal(raw, m) != nil || m.Platform != linuxPackageSuffix {
		return nil, packageError("整包清单不是 Linux x64 的，或者已损坏")
	}
	v, ok := ParseVersion(m.Version)
	if !ok || v.Display() != m.Version {
		return nil, packageError("整包清单里的版本号无效")
	}
	m.version = v
	if err := m.checkNames(); err != nil {
		return nil, err
	}
	return m, nil
}

// checkNames refuses a list that could reach outside the package, or that a file system might fold together.
func (m *linuxManifest) checkNames() error {
	bad := func(name string) error { return packageError("整包清单里有不安全的路径：%q", name) }
	if len(m.Files) > maxLinuxEntries {
		return packageError("整包清单里的文件太多")
	}
	spelled := map[string]string{strings.ToLower(manifestName): manifestName}
	for name, f := range m.Files {
		if !linuxPackagePath(name) || strings.EqualFold(name, manifestName) {
			return bad(name)
		}
		for p := name; p != "."; p = path.Dir(p) {
			low := strings.ToLower(p)
			if old, ok := spelled[low]; ok && old != p {
				return bad(name)
			}
			spelled[low] = p
			if _, isFile := m.Files[p]; isFile && p != name {
				return bad(name) // a file and a folder of one name
			}
		}
		if f.Link != "" {
			target, ok := m.Files[path.Join(path.Dir(name), f.Link)]
			if !linuxLibraryLink(name, f.Link) || f.Size != 0 || f.SHA256 != "" || !ok || target.Link != "" {
				return packageError("整包清单里有不安全的链接：%q", name)
			}
		} else if f.Size < 0 || f.Size > maxLinuxFile || !sha256Hex.MatchString(f.SHA256) {
			return packageError("整包清单里的 %q 没有有效的大小或 SHA-256", name)
		}
	}
	for _, name := range linuxPrograms[:2] {
		if f, ok := m.Files[name]; !ok || f.Size == 0 {
			return packageError("整包里没有 %s", name)
		}
	}
	return nil
}

// linuxLibraryLink: the only links a package may have, one library name for another in the same folder below a front end
// or the window program (ui/<name>/<folder>/...).
func linuxLibraryLink(name, target string) bool {
	return strings.HasPrefix(name, "ui/") && strings.Count(name, "/") >= 3 && linuxLibraryName.MatchString(target) && target != path.Base(name)
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func hashFileContext(ctx context.Context, name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, contextReader{ctx, f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// changedFile is a file that is not what the manifest says.
type changedFile struct{ name, why string }

const notInManifest = "not in the manifest"

// changedFiles are all of them, by name.
type changedFiles []changedFile

func (e changedFiles) Error() string {
	const most = 100
	var b strings.Builder
	for i, f := range e {
		if i == most {
			fmt.Fprintf(&b, "%d more\n", len(e)-most)
			break
		}
		fmt.Fprintf(&b, "%s: %s\n", f.name, f.why)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// verifyLinuxPackage compares dir with its manifest in both directions: every listed file is there and unchanged, and
// the package's folders hold nothing else, which a swap would take away. What differs is a changedFiles.
func verifyLinuxPackage(ctx context.Context, dir string, m *linuxManifest) error {
	seen := map[string]bool{}
	var changed changedFiles
	differs := func(name, why string) error {
		changed = append(changed, changedFile{name, why})
		return nil
	}
	for _, unit := range m.units() {
		if unit == manifestName {
			continue
		}
		if strings.HasPrefix(unit, "ui/") && !isRealDir(filepath.Join(dir, "ui")) {
			return changedFiles{{"ui", "not a folder"}}
		}
		err := filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(unit)), func(p string, d fs.DirEntry, err error) error {
			rel, relErr := filepath.Rel(dir, p)
			if relErr != nil {
				return relErr
			}
			name := filepath.ToSlash(rel)
			if errors.Is(err, fs.ErrNotExist) {
				return nil // its files are missing below
			}
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			want, ok := m.Files[name]
			if !ok {
				return differs(name, notInManifest)
			}
			seen[name] = true
			if info.Mode()&os.ModeSymlink != 0 {
				if link, err := os.Readlink(p); err != nil || want.Link == "" || link != want.Link {
					return differs(name, "another link")
				}
				return nil // checkNames: the target is a listed file, verified on its own
			}
			if !info.Mode().IsRegular() || want.Link != "" || info.Size() != want.Size {
				return differs(name, "another size or type")
			}
			sum, err := hashFileContext(ctx, p)
			if err != nil {
				return err
			}
			if sum != want.SHA256 {
				return differs(name, "another content")
			}
			if slices.Contains(linuxPrograms, name) && !executable(info) {
				return differs(name, "not executable")
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	for name := range m.Files {
		if !seen[name] {
			differs(name, "missing")
		}
	}
	if len(changed) == 0 {
		return nil
	}
	slices.SortFunc(changed, func(a, b changedFile) int { return strings.Compare(a.name, b.name) })
	return changed
}

// unpackLinuxPackage writes the archive of version into dest, a new folder outside the installation, and verifies it.
// Nothing in the archive is trusted: names, types, sizes and links are checked before anything is written, and links are
// made last, so that no file can be written through one.
func unpackLinuxPackage(ctx context.Context, input io.Reader, dest string, version Version) (*linuxManifest, error) {
	broken := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return badUpdateArchive("更新包已损坏").WithOutput(err.Error())
	}
	unsafe := func(name string) error {
		return badUpdateArchive("更新包内含不安全的文件位置或名称").WithOutput(fmt.Sprintf("%q", name))
	}
	zr, err := gzip.NewReader(input)
	if err != nil {
		return nil, broken(err)
	}
	defer zr.Close()
	limited := &io.LimitedReader{R: contextReader{ctx, zr}, N: maxLinuxUnpacked + 1} // the tar headers count, too
	tr := tar.NewReader(limited)
	top := "ModAVD-" + version.Display() + "-" + linuxPackageSuffix + "/"
	folder := map[string]bool{} // what the archive has, in lower case: true for a folder, also one only named in a path
	var names []string          // the files and links
	links := map[string]string{}
	var entries int
	var total int64
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, err
	}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, broken(err)
		}
		dir := h.Typeflag == tar.TypeDir
		if dir && h.Name == top {
			continue
		}
		name, ok := strings.CutPrefix(h.Name, top)
		if dir {
			name = strings.TrimSuffix(name, "/")
		}
		low := strings.ToLower(name)
		// the empty sdk folder shows a new user where the SDK goes
		if !ok || !linuxPackagePath(name) && !(dir && (name == "sdk" || name == "ui")) {
			return nil, unsafe(h.Name)
		}
		if isFolder, taken := folder[low]; taken && !(dir && isFolder) {
			return nil, unsafe(h.Name)
		}
		folder[low] = dir
		for p := path.Dir(low); p != "."; p = path.Dir(p) {
			if isFolder, known := folder[p]; known && !isFolder {
				return nil, unsafe(h.Name)
			}
			folder[p] = true
		}
		if !dir {
			names = append(names, name)
		}
		entries++
		if total += max(h.Size, 0); entries > maxLinuxEntries || h.Size > maxLinuxFile || total > maxLinuxUnpacked ||
			name == manifestName && h.Size > maxLinuxManifest {
			return nil, badUpdateArchive("更新包里的文件太多或太大").WithOutput(fmt.Sprintf("%q", h.Name))
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return nil, err
			}
		case tar.TypeReg:
			if free, err := diskFree(dest); err == nil && free < uint64(h.Size+linuxSpaceMargin) {
				return nil, linuxNoSpace(free, h.Size+linuxSpaceMargin)
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return nil, err
			}
			_, err = io.Copy(writeOnly{f}, tr)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			var local *os.PathError
			if errors.As(err, &local) {
				return nil, err // the drive, not the archive
			} else if err != nil {
				return nil, broken(err)
			}
		case tar.TypeSymlink:
			if !linuxLibraryLink(name, h.Linkname) {
				return nil, unsafe(h.Name + " -> " + h.Linkname)
			}
			links[target] = h.Linkname
		default:
			return nil, unsafe(h.Name)
		}
	}
	// The gzip checksum is at the end. A little padding may follow the last tar entry.
	if n, err := io.Copy(io.Discard, limited); err != nil {
		return nil, broken(err)
	} else if limited.N == 0 || n > 1<<20 {
		return nil, badUpdateArchive("更新包里的文件太多或太大")
	}
	for name, target := range links {
		if err := os.Symlink(target, name); err != nil {
			return nil, err
		}
	}
	m, err := readLinuxManifest(dest)
	if err != nil {
		return nil, badUpdateArchive("更新包的文件清单不能用").WithOutput(errs.LogText(err))
	}
	if m.version != version {
		return nil, badUpdateArchive("更新包的版本和发布的版本不一致").WithOutput(m.Version)
	}
	for _, name := range names {
		if _, ok := m.Files[name]; !ok && name != manifestName {
			return nil, badUpdateArchive("更新包里的文件和清单不一致").WithOutput(name + ": not in the manifest")
		}
	}
	if err := verifyLinuxPackage(ctx, dest, m); err != nil {
		var changed changedFiles
		if errors.As(err, &changed) {
			return nil, badUpdateArchive("更新包里的文件和清单不一致").WithOutput(changed.Error())
		}
		return nil, err
	}
	return m, nil
}

// writeOnly keeps io.Copy from looking for a faster way that would lose which side failed.
type writeOnly struct{ io.Writer }

func linuxNoSpace(free uint64, need int64) error {
	return errs.Newf(errs.PrecheckFailed, "安装目录所在的磁盘剩余 %d MB，更新约需 %d MB，请先清理", free>>20, need>>20)
}
