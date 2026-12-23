//go:build darwin || linux

package generation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func openPlanned(t *testing.T, base string) *Store {
	t.Helper()
	s, err := OpenStore(base, func(context.Context, Ref) error { return nil }, func(context.Context, Ref, string) error { return nil }, fixtureVolume)
	must(t, err)
	return s
}

func plannedStore(t *testing.T) (*Store, []string) {
	t.Helper()
	root := t.TempDir()
	first := filepath.Join(root, "one")
	second := filepath.Join(first, "two")
	s := openPlanned(t, filepath.Join(second, "install"))
	return s, []string{s.control(""), s.base, second, first, root}
}

func TestInitializeSyncOrder(t *testing.T) {
	s, paths := plannedStore(t)
	var volumes, synced []string
	s.volume = func(path string) error {
		volumes = append(volumes, path)
		return nil
	}
	s.syncDir = func(dir *os.File) error {
		if len(synced) == 0 {
			for _, lock := range []string{stateLock, trialLock} {
				info, err := os.Lstat(s.control(lock))
				must(t, err)
				if !info.Mode().IsRegular() {
					t.Fatal(info.Mode())
				}
			}
		}
		synced = append(synced, dir.Name())
		return syncDirectory(dir)
	}
	must(t, s.initialize())
	if !slices.Equal(synced, paths) || !slices.Equal(volumes, []string{paths[4], s.base}) {
		t.Fatal(synced, volumes)
	}
	synced = nil
	volumes = nil
	must(t, s.initialize())
	if !slices.Equal(synced, paths[:2]) || !slices.Equal(volumes, []string{s.base}) {
		t.Fatal(synced, volumes)
	}
}

func TestInitializeSyncFailure(t *testing.T) {
	for _, cause := range []error{syscall.EIO, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.EINVAL} {
		t.Run(cause.Error(), func(t *testing.T) {
			for i := range 5 {
				s, paths := plannedStore(t)
				for attempt := range 3 {
					if attempt == 2 {
						s = openPlanned(t, s.base)
					}
					var synced []string
					s.syncDir = func(dir *os.File) error {
						synced = append(synced, dir.Name())
						if dir.Name() == paths[i] {
							return cause
						}
						return syncDirectory(dir)
					}
					_, err := s.Activate(t.Context(), pair("a"), false)
					if !errors.Is(err, cause) || !slices.Equal(synced, paths[:i+1]) {
						t.Fatalf("attempt %d, failing %s: got %v, synced %v", attempt+1, paths[i], err, synced)
					}
					for _, name := range []string{activeFile, checkpointFile} {
						if _, err := os.Lstat(s.control(name)); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("unexpected %s: %v", name, err)
						}
					}
				}
				s.syncDir = syncDirectory
				got, err := s.Activate(t.Context(), pair("a"), false)
				if err != nil || got.Generation != pair("a") {
					t.Fatal(got, err)
				}
			}
		})
	}
}

func TestInitializeRetryAfterPartialLocks(t *testing.T) {
	s, paths := plannedStore(t)
	// A dangling link fails the second open even when the tests run as root.
	s.volume = func(path string) error {
		if path == s.base {
			must(t, os.Mkdir(s.control(""), 0700))
			return os.Symlink("missing", s.control(trialLock))
		}
		return nil
	}
	if _, err := s.Activate(t.Context(), pair("a"), false); !errors.Is(err, syscall.ELOOP) {
		t.Fatal(err)
	}
	original, err := os.Lstat(s.control(stateLock))
	must(t, err)
	must(t, os.Remove(s.control(trialLock)))
	s = openPlanned(t, s.base)
	var synced []string
	s.syncDir = func(dir *os.File) error {
		synced = append(synced, dir.Name())
		if dir.Name() == paths[4] {
			return syscall.EIO
		}
		return syncDirectory(dir)
	}
	if _, err := s.Activate(t.Context(), pair("a"), false); !errors.Is(err, syscall.EIO) || !slices.Equal(synced, paths) {
		t.Fatal(err, synced)
	}
	if _, err := os.Lstat(s.control(activeFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	s.syncDir = syncDirectory
	if got, err := s.Activate(t.Context(), pair("a"), false); err != nil || got.Generation != pair("a") {
		t.Fatal(got, err)
	}
	current, err := os.Lstat(s.control(stateLock))
	must(t, err)
	if !os.SameFile(original, current) {
		t.Fatal("replaced the first lock")
	}
}

func TestInitializeRetryFromPartialTree(t *testing.T) {
	s, paths := plannedStore(t)
	s.volume = func(path string) error {
		if path == paths[4] {
			must(t, os.Mkdir(paths[3], 0700))
			return os.WriteFile(paths[2], nil, 0600)
		}
		return nil
	}
	if err := s.initialize(); err == nil {
		t.Fatal("accepted a file as a directory")
	}
	must(t, os.Remove(paths[2]))
	s = openPlanned(t, s.base)
	var synced []string
	s.syncDir = func(dir *os.File) error {
		synced = append(synced, dir.Name())
		return syncDirectory(dir)
	}
	must(t, s.initialize())
	if !slices.Equal(synced, paths) {
		t.Fatal(synced)
	}
	if _, err := os.Lstat(filepath.Join(paths[4], s.markerName())); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left an installation marker", err)
	}
}

func TestInitializePopulatedSkipsStaleBoundary(t *testing.T) {
	for _, record := range []string{activeFile, checkpointFile} {
		t.Run(record, func(t *testing.T) {
			s, paths := plannedStore(t)
			s.syncDir = func(dir *os.File) error {
				if dir.Name() == paths[4] {
					return syscall.EIO
				}
				return syncDirectory(dir)
			}
			if err := s.initialize(); !errors.Is(err, syscall.EIO) {
				t.Fatal(err)
			}
			// Model a committed record with an old marker still visible.
			must(t, os.WriteFile(s.control(record), nil, 0600))
			s = openPlanned(t, s.base)
			var synced []string
			s.syncDir = func(dir *os.File) error {
				synced = append(synced, dir.Name())
				return syncDirectory(dir)
			}
			must(t, s.initialize())
			if !slices.Equal(synced, paths[:2]) {
				t.Fatal(synced)
			}
		})
	}
}

func TestInitializeMarkerReplacedDuringSync(t *testing.T) {
	s, paths := plannedStore(t)
	var replacement os.FileInfo
	path := filepath.Join(paths[4], s.markerName())
	s.syncDir = func(dir *os.File) error {
		if dir.Name() == paths[4] {
			must(t, os.Rename(path, path+".old"))
			must(t, os.Mkdir(path, 0700))
			var err error
			replacement, err = os.Lstat(path)
			must(t, err)
		}
		return syncDirectory(dir)
	}
	if _, err := s.Activate(t.Context(), pair("a"), false); !errors.Is(err, syscall.ESTALE) {
		t.Fatal(err)
	}
	current, err := os.Lstat(path)
	must(t, err)
	if !os.SameFile(replacement, current) {
		t.Fatal("removed another installer's marker")
	}
}

func TestInitializeRacedEntry(t *testing.T) {
	for _, kind := range []string{"directory", "symlink", "file", "writable"} {
		t.Run(kind, func(t *testing.T) {
			for i := range 4 {
				s, paths := plannedStore(t)
				target := t.TempDir()
				s.volume = func(path string) error {
					if path != paths[4] {
						return nil
					}
					must(t, os.MkdirAll(filepath.Dir(paths[i]), 0700))
					switch kind {
					case "symlink":
						return os.Symlink(target, paths[i])
					case "file":
						return os.WriteFile(paths[i], nil, 0600)
					case "writable":
						must(t, os.Mkdir(paths[i], 0700))
						return os.Chmod(paths[i], 0770)
					default:
						return os.Mkdir(paths[i], 0700)
					}
				}
				err := s.initialize()
				if (err == nil) != (kind == "directory") {
					t.Fatal(paths[i], err)
				}
				if _, err := os.Lstat(paths[i]); err != nil {
					t.Fatal("removed competing entry", err)
				}
				entries, err := os.ReadDir(target)
				must(t, err)
				if len(entries) != 0 {
					t.Fatal("wrote through link", entries)
				}
			}
		})
	}
}

func TestInitializeReplacedPath(t *testing.T) {
	for _, phase := range []string{"existing", "volume", "sync"} {
		t.Run(phase, func(t *testing.T) {
			for i := range 4 {
				s, paths := plannedStore(t)
				replace := func() {
					path := paths[i]
					must(t, os.Rename(path, path+".old"))
					must(t, os.Symlink(path+".old", path))
				}
				switch phase {
				case "existing":
					must(t, os.MkdirAll(paths[0], 0700))
					replace()
					if i != 0 {
						s.volume = func(string) error {
							t.Fatal("volume check followed a symlink")
							return nil
						}
					}
				case "volume":
					s.volume = func(path string) error {
						if path == s.base {
							if i == 0 {
								must(t, os.Mkdir(paths[0], 0700))
							}
							replace()
						}
						return nil
					}
				case "sync":
					s.syncDir = func(dir *os.File) error {
						if dir.Name() == paths[4] {
							replace()
						}
						return syncDirectory(dir)
					}
				}
				if err := s.initialize(); err == nil {
					t.Fatal("accepted replaced directory", paths[i])
				}
				if phase != "sync" {
					if _, err := os.Lstat(s.control(stateLock)); !errors.Is(err, os.ErrNotExist) {
						t.Fatal("lock created", err)
					}
				}
			}
		})
	}
}

func TestInitializePermissionAndVolume(t *testing.T) {
	s, paths := plannedStore(t)
	s.volume = func(path string) error {
		if path == s.base {
			return syscall.EXDEV
		}
		return nil
	}
	if err := s.initialize(); !errors.Is(err, syscall.EXDEV) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(paths[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		return
	}
	s.volume = fixtureVolume
	must(t, os.Chmod(s.base, 0500))
	defer os.Chmod(s.base, 0700)
	if err := s.initialize(); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
}

func TestInitializeMissingLock(t *testing.T) {
	for _, record := range []string{activeFile, checkpointFile} {
		for _, name := range []string{stateLock, trialLock} {
			t.Run(record+"/"+name, func(t *testing.T) {
				s := fixture(t)
				must(t, os.WriteFile(s.control(record), nil, 0600))
				must(t, os.Remove(s.control(name)))
				if err := s.initialize(); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if _, err := os.Lstat(s.control(name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("recreated lock", err)
				}
			})
		}
	}
}

func TestInitializeConcurrent(t *testing.T) {
	s, _ := plannedStore(t)
	// Both callers must finish looking for the ancestor before either
	// starts creating entries. Neither may remove the other's work.
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	s.volume = func(path string) error {
		if path != s.base {
			ready <- struct{}{}
			<-start
		}
		return nil
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- s.initialize() }()
	}
	<-ready
	<-ready
	close(start)
	for range 2 {
		must(t, <-done)
	}
	for _, name := range []string{stateLock, trialLock} {
		f, err := openPrivate(s.control(name), os.O_RDWR)
		must(t, err)
		must(t, f.Close())
	}
}

func TestInitializeAncestorIdentity(t *testing.T) {
	s, paths := plannedStore(t)
	ancestor := paths[3]
	must(t, os.Mkdir(ancestor, 0700))
	info, err := os.Lstat(ancestor)
	must(t, err)
	// Model a mount change without requiring mount privileges.
	info.Sys().(*syscall.Stat_t).Dev++
	if dir, err := s.openAncestor(ancestor, info); !errors.Is(err, syscall.EXDEV) {
		if dir != nil {
			dir.Close()
		}
		t.Fatal(err)
	}
	s.volume = func(path string) error {
		if path == ancestor {
			must(t, os.Rename(path, path+".old"))
			return os.Mkdir(path, 0700)
		}
		return nil
	}
	if err := s.initialize(); !errors.Is(err, syscall.ESTALE) {
		t.Fatal(err)
	}
}
