//go:build darwin || linux

package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"modavd/internal/posix"
)

const (
	groupOrOtherWrite = 0o022

	activeFile     = "active.json"
	checkpointFile = "checkpoint.json"
	stateLock      = "state.lock"
	trialLock      = "trial.lock"
)

// Store addresses one trusted installation, never the currently selected
// portable root. The slow operations run outside the state lock.
type Store struct {
	base         string
	volume       func(string) error
	verify       func(context.Context, Ref) error
	trial        func(context.Context, Ref, string) error
	syncDir      func(*os.File) error
	lockWait     time.Duration
	trialTimeout time.Duration
}

func (s *Store) control(name string) string { return filepath.Join(s.base, "control", name) }

func syncDirectory(dir *os.File) error { return posix.SyncFile(dir) }

func openDirectory(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		err = checkDirectory(path, info)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func privateDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return checkDirectory(path, info)
}

func checkDirectory(path string, info os.FileInfo) error {
	if !info.IsDir() || info.Mode().Perm()&groupOrOtherWrite != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("unsafe installation directory %s", path)
	}
	return nil
}

// OpenStore binds state to a private directory. It does not create files.
// The caller supplies a volume check, component verifier and trial runner.
// None is selected by a record on disk. The verifier may run concurrently
// with a trial or a read-only lookup.
func OpenStore(base string, verify func(context.Context, Ref) error, trial func(context.Context, Ref, string) error, volume func(string) error) (*Store, error) {
	if !filepath.IsAbs(base) || verify == nil || trial == nil || volume == nil {
		return nil, ErrInvalid
	}
	return &Store{base: filepath.Clean(base), volume: volume, verify: verify, trial: trial, syncDir: syncDirectory, lockWait: 2 * time.Second, trialTimeout: 15 * time.Second}, nil
}

// Only Activate may create the layout. Read-only lookup and recovery must
// never create a missing lock on an existing store.
func (s *Store) initialize() error {
	ancestor := s.base
	var missing []string
	var info os.FileInfo
	for {
		var err error
		info, err = os.Lstat(physicalAncestor(ancestor))
		if err == nil {
			break
		}
		parent := filepath.Dir(ancestor)
		if !errors.Is(err, os.ErrNotExist) || parent == ancestor {
			return err
		}
		missing = append(missing, filepath.Base(ancestor))
		ancestor = parent
	}
	parent, err := s.openAncestor(ancestor, info)
	if err != nil {
		return err
	}
	dirs := []*os.File{parent}
	defer func() {
		for _, dir := range dirs {
			dir.Close()
		}
	}()
	if err := s.volume(ancestor); err != nil {
		return err
	}

	// An interrupted install can leave any prefix of the path visible.
	// Establish the flush boundary before the first mkdir, including when
	// another process has already created some of the missing components.
	above, marker, err := s.installBoundary(parent)
	if err != nil {
		return err
	}
	if marker != nil {
		defer marker.Close()
		dirs = append(above, parent)
		if err := s.checkLayout(dirs); err != nil {
			return err
		}
		if err := checkEntry(dirs[0], marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// Include raced EEXIST entries in the flush, without assuming we own
	// their creation. Never remove a partial tree on error.
	slices.Reverse(missing)
	for _, name := range append(missing, "control") {
		child, err := makeDirectory(parent, name)
		if err != nil {
			return err
		}
		dirs = append(dirs, child)
		if err := checkEntry(parent, child); err != nil {
			return err
		}
		if child.Name() == s.base {
			if err := s.volume(s.base); err != nil {
				return err
			}
		}
		parent = child
	}
	if err := s.checkLayout(dirs); err != nil {
		return err
	}
	for _, name := range []string{stateLock, trialLock} {
		if err := initializeLock(parent, name); err != nil {
			return err
		}
	}
	for _, dir := range slices.Backward(dirs) {
		if err := s.syncDir(dir); err != nil {
			return &os.PathError{Op: "sync", Path: dir.Name(), Err: err}
		}
	}
	if err := s.checkLayout(dirs); err != nil {
		return err
	}
	if marker == nil {
		return nil
	}
	// A concurrent installer may already have completed the flush.
	err = checkEntry(dirs[0], marker)
	if err == nil {
		err = unix.Unlinkat(int(dirs[0].Fd()), filepath.Base(marker.Name()), unix.AT_REMOVEDIR)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) markerName() string {
	return ".modavd-init-" + hash([]byte(physicalAncestor(s.base)))
}

// The location of this empty private directory identifies the original
// ancestor. An atomic mkdir leaves no partially written record to parse.
// Do not consult it on a populated store, even if a stale marker survived.
func (s *Store) installBoundary(parent *os.File) ([]*os.File, *os.File, error) {
	if parent.Name() == s.base {
		fd, err := unix.Openat(int(parent.Fd()), "control", directoryFlags, 0)
		if err == nil {
			populated, err := hasRecords(fd)
			unix.Close(fd)
			if err != nil || populated {
				return nil, nil, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
	}
	name := s.markerName()
	// Probe only from pinned FDs. Retain the chain for the flush only if
	// we find a marker, and never walk above a macOS system alias.
	var above []*os.File
	defer func() {
		for _, dir := range above {
			dir.Close()
		}
	}()
	for current := parent; current.Name() != "/"; {
		path := filepath.Dir(current.Name())
		if physicalAncestor(path) != filepath.Dir(physicalAncestor(current.Name())) {
			break
		}
		fd, err := unix.Openat(int(current.Fd()), "..", directoryFlags, 0)
		if err != nil {
			return nil, nil, err
		}
		current = os.NewFile(uintptr(fd), path)
		above = append(above, current)
		fd, err = unix.Openat(int(current.Fd()), name, directoryFlags, 0)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		slices.Reverse(above)
		chain := above
		above = nil // Transfer the open descriptors to initialize.
		return chain, os.NewFile(uintptr(fd), filepath.Join(path, name)), nil
	}
	if parent.Name() == s.base {
		return nil, nil, nil
	}
	marker, err := makeDirectory(parent, name)
	if errors.Is(err, os.ErrNotExist) {
		// A peer completed between mkdirat(EEXIST) and openat.
		marker, err = makeDirectory(parent, name)
	}
	return nil, marker, err
}

func hasRecords(fd int) (bool, error) {
	for _, name := range []string{activeFile, checkpointFile} {
		var st unix.Stat_t
		err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

const directoryFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// macOS exposes its temporary directories via these system aliases.
// Walk the fixed physical paths, never a caller-supplied link target.
func physicalAncestor(path string) string {
	if runtime.GOOS == "darwin" {
		root, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		if root == "var" || root == "tmp" {
			return "/private" + path
		}
	}
	return path
}

// Walk existing components too: O_NOFOLLOW on the last component alone
// would accept a link higher up. System parents need not be user-owned.
func (s *Store) openAncestor(path string, expected os.FileInfo) (*os.File, error) {
	dir, err := os.Open("/")
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(physicalAncestor(path), "/") {
		if name == "" {
			continue
		}
		fd, err := unix.Openat(int(dir.Fd()), name, directoryFlags, 0)
		dir.Close()
		if err != nil {
			return nil, &os.PathError{Op: "openat", Path: path, Err: err}
		}
		dir = os.NewFile(uintptr(fd), path)
	}
	actual, err := dir.Stat()
	if err == nil && expected.Sys().(*syscall.Stat_t).Dev != actual.Sys().(*syscall.Stat_t).Dev {
		err = syscall.EXDEV
	}
	if err == nil && !os.SameFile(expected, actual) {
		err = syscall.ESTALE
	}
	if err == nil && path == s.base {
		err = checkDirectory(path, actual)
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func makeDirectory(parent *os.File, name string) (*os.File, error) {
	d := int(parent.Fd())
	path := filepath.Join(parent.Name(), name)
	if err := unix.Mkdirat(d, name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, &os.PathError{Op: "mkdirat", Path: path, Err: err}
	}
	fd, err := unix.Openat(d, name, directoryFlags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// An open FD survives a rename. Confirm the visible path still names the
// pinned directories before creating locks and again after the last sync.
func (s *Store) checkLayout(dirs []*os.File) error {
	ancestor := dirs[0]
	info, err := ancestor.Stat()
	if err != nil {
		return err
	}
	current, err := s.openAncestor(ancestor.Name(), info)
	if err != nil {
		return err
	}
	current.Close()
	for i, dir := range dirs[1:] {
		if err := checkEntry(dirs[i], dir); err != nil {
			return err
		}
	}
	return nil
}

// Check the pinned FD against its parent's entry, including on retries
// where both directories were already present.
func checkEntry(parent, dir *os.File) error {
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	parentInfo, err := parent.Stat()
	if err != nil {
		return err
	}
	var entry unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), filepath.Base(dir.Name()), &entry, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	pinned := info.Sys().(*syscall.Stat_t)
	if entry.Dev != pinned.Dev || pinned.Dev != parentInfo.Sys().(*syscall.Stat_t).Dev {
		return syscall.EXDEV
	}
	if entry.Ino != pinned.Ino {
		return syscall.ESTALE
	}
	return checkDirectory(dir.Name(), info)
}

// Missing locks on a populated store require repair. Recreating one
// could put two live owners on different inodes.
func initializeLock(dir *os.File, name string) error {
	path := filepath.Join(dir.Name(), name)
	f, err := openPrivateAt(dir, path, os.O_RDWR)
	if errors.Is(err, os.ErrNotExist) {
		populated, e := hasRecords(int(dir.Fd()))
		if e != nil {
			return e
		}
		if populated {
			return err
		}
		f, err = openPrivateAt(dir, path, os.O_RDWR|os.O_CREATE|os.O_EXCL)
		if errors.Is(err, os.ErrExist) {
			f, err = openPrivateAt(dir, path, os.O_RDWR)
		} else if err == nil {
			return errors.Join(posix.SyncFile(f), f.Close())
		}
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func openPrivate(path string, flags int) (*os.File, error) {
	dir, err := openDirectory(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return openPrivateAt(dir, path, flags)
}

func openPrivateAt(dir *os.File, path string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), filepath.Base(path), flags|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err == nil {
		if !posix.OwnedFile(info) || info.Mode().Perm()&groupOrOtherWrite != 0 {
			err = fmt.Errorf("unsafe control file %s", path)
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (s *Store) lock(ctx context.Context, name string) (*os.File, error) {
	if err := privateDir(s.base); err != nil {
		return nil, err
	}
	if err := privateDir(s.control("")); err != nil {
		return nil, err
	}
	if err := s.volume(s.base); err != nil {
		return nil, err
	}
	path := s.control(name)
	f, err := openPrivate(path, os.O_RDWR)
	if err != nil {
		return nil, err
	}
	waitCtx := ctx
	if s.lockWait > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, s.lockWait)
		defer cancel()
	}
	err = posix.LockFile(waitCtx, f, syscall.LOCK_EX, s.lockWait > 0)
	if err == nil {
		return f, nil
	}
	f.Close()
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, syscall.EWOULDBLOCK), errors.Is(err, context.DeadlineExceeded):
		return nil, ErrBusy
	case errors.Is(err, syscall.ESTALE):
		return nil, ErrStale
	}
	return nil, err
}

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := openPrivate(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, ErrInvalid
	}
	return b, err
}

func (s *Store) read(name string, dst interface{ valid() bool }) error {
	if err := privateDir(s.base); err != nil {
		return err
	}
	if err := privateDir(s.control("")); err != nil {
		return err
	}
	b, err := readBounded(s.control(name), maxRecord)
	if err != nil {
		return err
	}
	return decodeRecord(b, name, dst)
}

// Recovery must not accept a record that an ordinary read would reject.
func decodeRecord(b []byte, name string, dst interface{ valid() bool }) error {
	if err := schema(b, name); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil || !dst.valid() {
		return ErrInvalid
	}
	return nil
}

func (s *Store) state() (*state, error) {
	var v state
	if err := s.read(activeFile, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) checkpoint() (*checkpoint, error) {
	var c checkpoint
	if err := s.read(checkpointFile, &c); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

// Keep the parent open across create, replacement and directory sync.
// A failed write cannot change an existing record.
func (s *Store) replace(path string, data []byte) error {
	if len(data) > maxRecord {
		return ErrInvalid
	}
	dir, err := openDirectory(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	d := int(dir.Fd())
	tmp := ".pending-" + newID()
	fd, err := unix.Openat(d, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	_, err = f.Write(data)
	if err == nil {
		err = posix.SyncFile(f)
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = unix.Renameat(d, tmp, d, filepath.Base(path))
	}
	if err != nil {
		_ = unix.Unlinkat(d, tmp, 0)
		return err
	}
	if err = s.syncDir(dir); err != nil {
		return fmt.Errorf("%w: %w", ErrUnconfirmed, err)
	}
	return nil
}

// An earlier writer may have died between rename and directory sync. Confirm
// the visible namespace before spending another attempt or collecting assets.
func (s *Store) confirm() error {
	dir, err := openDirectory(s.control(""))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := s.syncDir(dir); err != nil {
		return fmt.Errorf("%w: %w", ErrUnconfirmed, err)
	}
	return nil
}

// change rereads state under the short lock. No callback can retain the lock
// through a verification or a subprocess. A nil change leaves bytes untouched.
func (s *Store) change(ctx context.Context, edit func(*state) (bool, error)) error {
	lock, err := s.lock(ctx, stateLock)
	if err != nil {
		return err
	}
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	st, err := s.state()
	if errors.Is(err, os.ErrNotExist) {
		cp, e := s.checkpoint()
		if e != nil {
			return e
		}
		// A healthy checkpoint means that this is not the first activation.
		// Require explicit recovery before accepting a replacement.
		if cp != nil {
			return ErrBlocked
		}
		st = &state{Schema: 1, Bad: []fault{}}
	} else if err != nil {
		return err
	} else if _, err = s.usableCheckpoint(); err != nil {
		return err
	}
	changed, err := edit(st)
	if err != nil || !changed {
		return err
	}
	if err = s.confirm(); err != nil {
		return err
	}
	st.RecordID = newID()
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err = s.replace(s.control(activeFile), data); !errors.Is(err, ErrUnconfirmed) {
		return err
	}
	// The rename succeeded but the parent sync did not. Reacquire, compare
	// the entire record (including operation and attempt IDs) and sync again.
	lock.Close()
	lock, relock := s.lock(ctx, stateLock)
	if relock != nil {
		return errors.Join(err, relock)
	}
	seen, readErr := readBounded(s.control(activeFile), maxRecord)
	if readErr != nil || !bytes.Equal(data, seen) {
		return errors.Join(err, readErr)
	}
	if e := s.confirm(); e != nil {
		return errors.Join(err, e)
	}
	return nil
}

// Only a valid active record permits ignoring a damaged candidate.
// Filesystem errors and future formats always propagate.
func (s *Store) usableCheckpoint() (*checkpoint, error) {
	cp, err := s.checkpoint()
	if errors.Is(err, ErrInvalid) {
		return nil, nil
	}
	return cp, err
}

func (s *Store) refresh(ctx context.Context, commit string) error {
	lock, err := s.lock(ctx, stateLock)
	if err != nil {
		return err
	}
	defer lock.Close()
	st, err := s.state()
	if err != nil {
		return err
	}
	if st.Active == nil || *st.CommitID != commit || st.bad(st.Active.ID) {
		return ErrStale
	}
	cp, err := s.usableCheckpoint()
	if err != nil {
		return err
	}
	if cp == nil {
		cp = &checkpoint{Schema: 1}
	}
	cp.CommitID, cp.LastKnownGood = commit, *st.LastKnownGood
	data, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	if err = s.replace(s.control(checkpointFile), data); err != nil {
		return err
	}
	s.pruneRecords()
	return nil
}

// A confirmed checkpoint and state.lock exclude live temp writers. Keep
// the three latest damaged records for diagnosis. Cleanup is best effort
// and never affects the already committed selection or persistent locks.
func (s *Store) pruneRecords() {
	dir, err := openDirectory(s.control(""))
	if err != nil {
		return
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return
	}
	var damaged []os.FileInfo
	for _, e := range entries {
		name := e.Name()
		id, pending := strings.CutPrefix(name, ".pending-")
		if !pending {
			rest, ok := strings.CutPrefix(name, "damaged-")
			if !ok {
				continue
			}
			id, ok = strings.CutSuffix(rest, ".json")
			if !ok {
				continue
			}
		}
		if !uuid.MatchString(id) {
			continue
		}
		info, err := e.Info()
		if err != nil || !posix.OwnedFile(info) || info.Mode().Perm() != 0600 {
			continue
		}
		if pending {
			_ = unix.Unlinkat(int(dir.Fd()), name, 0)
		} else {
			damaged = append(damaged, info)
		}
	}
	sort.Slice(damaged, func(i, j int) bool { return damaged[i].ModTime().After(damaged[j].ModTime()) })
	for i := 3; i < len(damaged); i++ {
		_ = unix.Unlinkat(int(dir.Fd()), damaged[i].Name(), 0)
	}
}
