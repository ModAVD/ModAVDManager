//go:build darwin && arm64 && cgo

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
	"syscall"
	"time"

	"modavd/internal/macos"
)

const (
	activeFile     = "active.json"
	checkpointFile = "checkpoint.json"
	stateLock      = "state.lock"
	trialLock      = "trial.lock"
)

// Store addresses one trusted installation, never the currently selected
// portable root. The slow operations run outside the state lock.
type Store struct {
	base     string
	verify   func(context.Context, Ref) error
	trial    func(context.Context, Ref, string) error
	syncDir  func(string) error
	lockWait time.Duration
}

func (s *Store) control(name string) string { return filepath.Join(s.base, "control", name) }

func syncDirectory(path string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func privateDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("unsafe installation directory %s", path)
	}
	return nil
}

// OpenStore binds state to a private directory. It does not create files.
// The caller must supply both the component verifier and the trial runner.
// Neither is selected by a record on disk. The verifier may run concurrently
// with a trial or a read-only lookup.
func OpenStore(base string, verify func(context.Context, Ref) error, trial func(context.Context, Ref, string) error) (*Store, error) {
	if !filepath.IsAbs(base) || verify == nil || trial == nil {
		return nil, ErrInvalid
	}
	return &Store{base: filepath.Clean(base), verify: verify, trial: trial, syncDir: syncDirectory, lockWait: 2 * time.Second}, nil
}

// Only Activate may create the layout. Read-only lookup and recovery must
// never create a missing lock on an existing store.
func (s *Store) initialize() error {
	if err := os.MkdirAll(s.base, 0700); err != nil {
		return err
	}
	if err := privateDir(s.base); err != nil {
		return err
	}
	var rootStat syscall.Stat_t
	if err := syscall.Stat(s.base, &rootStat); err != nil {
		return err
	}
	volume, err := macos.VolumeFileSystem(s.base)
	if err != nil {
		return err
	}
	if volume != "apfs" {
		return errors.New("local APFS installation required")
	}
	control := s.control("")
	if err := os.Mkdir(control, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := privateDir(control); err != nil {
		return err
	}
	var stat syscall.Stat_t
	if err := syscall.Stat(control, &stat); err != nil {
		return err
	}
	if stat.Dev != rootStat.Dev {
		return syscall.EXDEV
	}
	flags := os.O_RDWR
	// Missing locks on a populated store require repair. Recreating one
	// could put two live owners on different inodes.
	if _, e := os.Lstat(s.control(activeFile)); errors.Is(e, os.ErrNotExist) {
		if _, e = os.Lstat(s.control(checkpointFile)); errors.Is(e, os.ErrNotExist) {
			flags |= os.O_CREATE
		}
	}
	for _, name := range []string{stateLock, trialLock} {
		f, err := openPrivate(s.control(name), flags)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	for _, dir := range []string{s.control(""), s.base} {
		if err := syncDirectory(dir); err != nil {
			return err
		}
	}
	return nil
}

func openPrivate(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		st := info.Sys().(*syscall.Stat_t)
		if !info.Mode().IsRegular() || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0022 != 0 {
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
	path := s.control(name)
	f, err := openPrivate(path, os.O_RDWR)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(s.lockWait)
	for {
		if err = ctx.Err(); err != nil {
			break
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			info, e := f.Stat()
			current, ce := os.Lstat(path)
			if e == nil && ce == nil && os.SameFile(info, current) {
				return f, nil
			}
			err = ErrStale
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
		left := time.Until(deadline)
		if left <= 0 {
			err = ErrBusy
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(min(25*time.Millisecond, left)):
		}
	}
	f.Close()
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

func (s *Store) read(name string, dst any) error {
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
	if err = schema(b); err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func (s *Store) state() (*State, error) {
	var v State
	if err := s.read(activeFile, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) checkpoint() (*Checkpoint, error) {
	var c Checkpoint
	if err := s.read(checkpointFile, &c); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

func writeTemp(dir string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (s *Store) replace(path string, data []byte) error {
	if len(data) > maxRecord {
		return ErrInvalid
	}
	dir := filepath.Dir(path)
	tmp, err := writeTemp(dir, data)
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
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
	if err := s.syncDir(s.control("")); err != nil {
		return fmt.Errorf("%w: %w", ErrUnconfirmed, err)
	}
	return nil
}

// change rereads state under the short lock. No callback can retain the lock
// through a verification or a subprocess. A nil change leaves bytes untouched.
func (s *Store) change(ctx context.Context, edit func(*State) (bool, error)) error {
	lock, err := s.lock(ctx, stateLock)
	if err != nil {
		return err
	}
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	cp, err := s.checkpoint()
	if err != nil {
		return err
	}
	st, err := s.state()
	if errors.Is(err, os.ErrNotExist) {
		// A healthy checkpoint means that this is not the first activation.
		// Require explicit recovery before accepting a replacement.
		if cp != nil {
			return ErrBlocked
		}
		st = &State{Schema: 1, Bad: []Fault{}}
	} else if err != nil {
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
	if e := s.syncDir(s.control("")); e != nil {
		return errors.Join(err, e)
	}
	return nil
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
	cp, err := s.checkpoint()
	if err != nil {
		return err
	}
	if cp == nil {
		cp = &Checkpoint{Schema: 1}
	}
	cp.CommitID, cp.LastKnownGood = commit, *st.LastKnownGood
	data, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	return s.replace(s.control(checkpointFile), data)
}
