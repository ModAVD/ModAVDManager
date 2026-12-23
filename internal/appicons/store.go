package appicons

// The cache: <root>\app-icons\<sha256>.png, one picture per content, and one list per instance, mas_<i>.json. A list
// says whose it is by the instance's createdAt: an index that was deleted and taken again (by AUTO-MAS too, which
// does not know these files) does not show the old instance's apps. Every change holds root.LockAppIcons.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"modavd/internal/root"
)

const (
	// IconEdge is the width and height of every icon; MaxIconBytes the largest picture kept.
	IconEdge     = 144
	MaxIconBytes = 256 << 10
)

// ErrGone: the instance the apps were read from is no longer there (deleted meanwhile, or its index taken again).
var ErrGone = errors.New("instance is gone")

// Entry is one app of a stored list.
type Entry struct {
	Package string `json:"package"`
	Name    string `json:"name,omitempty"`
	System  bool   `json:"system"`
	Icon    string `json:"icon,omitempty"` // the picture's SHA-256; "" when the app has none
}

// List is an instance's stored apps: third-party ones first, then system ones, each by name.
type List struct {
	Instance string  `json:"instance"` // the instance's createdAt, see Owner
	At       string  `json:"at"`       // when the guest was asked, RFC 3339; "" when it never was
	Apps     []Entry `json:"apps"`
}

var (
	hashName  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	indexName = regexp.MustCompile(`^` + root.AvdNamePrefix + `[0-9]+\.json$`)
)

// Owner tells instance i apart from an earlier one of the same index: its createdAt ("" when it has none). ok is
// false when there is no instance i.
func Owner(r *root.Root, i int) (owner string, ok bool) {
	meta := r.InstanceMeta(i)
	if meta.Len() > 0 {
		owner, _ = meta.Get("createdAt").Str()
		return owner, true
	}
	_, err := os.Stat(filepath.Join(r.AvdHome(), root.AvdName(i)+".ini"))
	return "", err == nil
}

// Load is instance i's stored list; empty when nothing was stored for this instance.
func Load(r *root.Root, i int) List {
	owner, ok := Owner(r, i)
	l, err := readList(listPath(r, i))
	if !ok || err != nil || l.Instance != owner {
		return List{}
	}
	return l
}

// Save stores the apps read from instance i at the time at. owner is what Owner said before the guest was asked:
// ErrGone when that instance is gone. A picture that is not a PNG of the right size is left out, its app kept.
// changed reports that the apps differ from what was stored.
func Save(r *root.Root, i int, owner string, apps []App, at time.Time) (changed bool, err error) {
	dir := r.AppIconsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	unlock, err := r.LockAppIcons()
	if err != nil {
		return false, err
	}
	defer unlock()
	if now, ok := Owner(r, i); !ok || now != owner {
		return false, ErrGone
	}
	l := List{Instance: owner, At: at.Format(time.RFC3339), Apps: make([]Entry, 0, len(apps))}
	for _, a := range apps {
		e := Entry{Package: a.Package, Name: a.Name, System: a.System}
		if validIcon(a.Icon) {
			sum := sha256.Sum256(a.Icon)
			e.Icon = hex.EncodeToString(sum[:])
			path := filepath.Join(dir, e.Icon+".png")
			if old, err := root.ReadFileShared(path); err != nil || !bytes.Equal(old, a.Icon) {
				if err := writeFile(path, a.Icon); err != nil {
					return false, err
				}
			}
		}
		l.Apps = append(l.Apps, e)
	}
	slices.SortFunc(l.Apps, compareEntries)
	old, oldErr := readList(listPath(r, i))
	if err := writeList(listPath(r, i), l); err != nil {
		return false, err
	}
	collect(dir)
	return oldErr != nil || old.Instance != owner || !slices.Equal(old.Apps, l.Apps), nil
}

// Remove forgets instance i's list and the pictures no other list names.
func Remove(r *root.Root, i int) error {
	unlock, err := lockExisting(r)
	if unlock == nil {
		return err
	}
	defer unlock()
	return removeList(r, i)
}

// Copy gives instance dst, a copy of src, src's list (none when src has none).
func Copy(r *root.Root, src, dst int) error {
	unlock, err := lockExisting(r)
	if unlock == nil {
		return err
	}
	defer unlock()
	l := Load(r, src)
	owner, ok := Owner(r, dst)
	if !ok || l.At == "" {
		return removeList(r, dst)
	}
	l.Instance = owner
	if err := writeList(listPath(r, dst), l); err != nil {
		return err
	}
	collect(r.AppIconsDir())
	return nil
}

// Image is the stored picture with that SHA-256; fs.ErrNotExist for anything that is not one, so that no other file
// can be asked for.
func Image(r *root.Root, hash string) ([]byte, error) {
	if !hashName.MatchString(hash) {
		return nil, fs.ErrNotExist
	}
	path := filepath.Join(r.AppIconsDir(), hash+".png")
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() > MaxIconBytes {
		return nil, fs.ErrNotExist
	}
	return root.ReadFileShared(path)
}

// lockExisting is LockAppIcons when the folder is there; a nil unlock with a nil error when nothing was ever stored.
func lockExisting(r *root.Root) (func(), error) {
	if _, err := os.Stat(r.AppIconsDir()); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return r.LockAppIcons()
}

func removeList(r *root.Root, i int) error {
	if err := os.Remove(listPath(r, i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	collect(r.AppIconsDir())
	return nil
}

func listPath(r *root.Root, i int) string {
	return filepath.Join(r.AppIconsDir(), root.AvdName(i)+".json")
}

func readList(path string) (List, error) {
	data, err := root.ReadFileShared(path)
	if err != nil {
		return List{}, err
	}
	var l List
	if err := json.Unmarshal(data, &l); err != nil {
		return List{}, err
	}
	return l, nil
}

func writeList(path string, l List) error {
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return writeFile(path, data)
}

// writeFile writes a temporary file beside path and renames it over path: a reader never sees half a file.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone after the rename
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return root.ReplaceWithRetryContext(context.Background(), f.Name(), path)
}

// collect removes the pictures no list names, and temporary files a killed writer left (the caller holds the lock, so
// nobody is writing). Best effort: when a list cannot be read, no picture is removed.
func collect(dir string) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	named := map[string]bool{}
	for _, f := range files {
		if !indexName.MatchString(f.Name()) {
			continue
		}
		l, err := readList(filepath.Join(dir, f.Name()))
		if err != nil {
			return
		}
		for _, a := range l.Apps {
			named[a.Icon] = true
		}
	}
	for _, f := range files {
		hash, picture := strings.CutSuffix(f.Name(), ".png")
		if picture && hashName.MatchString(hash) && !named[hash] || strings.HasSuffix(f.Name(), ".tmp") {
			_ = os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}

func validIcon(data []byte) bool {
	if len(data) == 0 || len(data) > MaxIconBytes {
		return false
	}
	// The size first: a small file can claim a picture that takes gigabytes to decode.
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != IconEdge || cfg.Height != IconEdge {
		return false
	}
	_, err = png.Decode(bytes.NewReader(data))
	return err == nil
}

// compareEntries: third-party apps first, then system ones, each by the name shown.
func compareEntries(a, b Entry) int {
	rank := func(e Entry) int {
		if e.System {
			return 1
		}
		return 0
	}
	shown := func(e Entry) string { return strings.ToLower(cmp.Or(e.Name, e.Package)) }
	return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(shown(a), shown(b)), strings.Compare(a.Package, b.Package))
}
