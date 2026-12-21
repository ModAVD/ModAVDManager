//go:build darwin || linux

package baseline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The fixture exercises disk handling only. Its ext4 magic and affirmative
// audit are deliberately synthetic. It is not a bootable or sanitized AVD.
type guest struct {
	builds   atomic.Int32
	prepare  func(string) error
	auditErr error
}

func TestCollectCleansOnlyKnownIdleTreesAndLocks(t *testing.T) {
	c, k, _ := setup(t)
	id := k.ID()
	lock, err := c.lock(t.Context(), id, syscall.LOCK_EX, false)
	must(t, err)
	stage := filepath.Join(c.dir, ".building-"+id+"-1234")
	must(t, os.Mkdir(stage, 0700))
	must(t, os.WriteFile(filepath.Join(stage, diskName), nil, 0600))
	unknown := filepath.Join(c.dir, ".building-"+id+"-5678")
	must(t, os.Mkdir(unknown, 0700))
	must(t, os.Symlink(filepath.Join(stage, diskName), filepath.Join(unknown, diskName)))
	_, err = c.Collect(t.Context(), 1, 0)
	must(t, err)
	if _, err := os.Stat(stage); err != nil {
		t.Fatal("collected live stage", err)
	}
	must(t, lock.Close())
	_, err = c.Collect(t.Context(), 1, 0)
	must(t, err)
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("known stage not collected", err)
	}
	if _, err := os.Lstat(lock.Name()); err != nil {
		t.Fatal("skipped sibling lost its lock", err)
	}
	if _, err := os.Lstat(filepath.Join(unknown, diskName)); err != nil {
		t.Fatal("removed an unknown tree", err)
	}
	must(t, os.Remove(filepath.Join(unknown, diskName)))
	_, err = c.Collect(t.Context(), 1, 0)
	must(t, err)
	for _, path := range []string{unknown, lock.Name()} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(path, err)
		}
	}
}

func TestCollectKeepsOrphanLockAcrossEviction(t *testing.T) {
	c, k, g := setup(t)
	lease, err := c.Acquire(t.Context(), k, g)
	must(t, err)
	must(t, lease.Close())
	lock := filepath.Join(c.dir, k.ID()+".lock")
	original, err := os.Lstat(lock)
	must(t, err)
	tree := filepath.Join(c.dir, ".evict-"+k.ID()+"-1234")
	donor := filepath.Join(tree, ".sysprep-1234")
	must(t, os.Mkdir(tree, 0700))
	must(t, os.Mkdir(donor, 0700))
	removed, err := c.Collect(t.Context(), 1, 0)
	must(t, err)
	if len(removed) != 1 || removed[0] != k.ID() {
		t.Fatalf("expected idle baseline eviction, got %v", removed)
	}
	if now, err := os.Lstat(lock); err != nil || !os.SameFile(now, original) {
		t.Fatal("eviction lost an interrupted donor's lock", err)
	}
	must(t, os.Remove(donor))
	_, err = c.Collect(t.Context(), 1, 0)
	must(t, err)
	for _, path := range []string{tree, lock} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("orphan or idle lock not reclaimed", path, err)
		}
	}
}

func TestCollectContinuesAfterOrphanFailure(t *testing.T) {
	c, k, g := setup(t)
	id := strings.Repeat("0", 64)
	orphan := filepath.Join(c.dir, ".evict-"+id+"-1234")
	must(t, os.Mkdir(orphan, 0700))
	must(t, os.Symlink("missing", filepath.Join(c.dir, id+".lock")))
	l, err := c.Acquire(t.Context(), k, g)
	must(t, err)
	must(t, l.Close())
	removed, err := c.Collect(t.Context(), 1, 0)
	if err == nil || len(removed) != 1 || removed[0] != k.ID() {
		t.Fatal(err, removed)
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatal(err)
	}
}

func TestReserveCheckedAfterCopy(t *testing.T) {
	c, k, g := setup(t)
	l, err := c.Acquire(t.Context(), k, g)
	must(t, err)
	defer l.Close()
	dir := t.TempDir()
	l.ops.volumes = nil
	first := true
	l.ops.free = func(*os.File) (uint64, error) {
		if first {
			first = false
			return dataSize + 1, nil
		}
		return 0, nil
	}
	if _, err = l.Derive(t.Context(), dir, 1); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func fixture() *guest { return &guest{} }

const dataSize = 64 << 20

func (g *guest) Build(_ context.Context, _ Key, path string) (string, error) {
	g.builds.Add(1)
	if g.prepare != nil {
		return "", g.prepare(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err = f.Truncate(dataSize); err != nil {
		return "", err
	}
	if _, err = f.WriteAt([]byte{0x53, 0xef}, 1080); err != nil {
		return "", err
	}
	_, err = f.WriteAt([]byte("last"), dataSize-4)
	return "", err
}
func (g *guest) Audit(context.Context, Key, Image) error {
	return g.auditErr
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func setup(t *testing.T) (*Cache, Key, *guest) {
	t.Helper()
	c, err := Open(t.TempDir())
	must(t, err)
	t.Cleanup(func() {
		_ = filepath.WalkDir(c.dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				return os.Chmod(path, 0700)
			}
			return err
		})
	})
	return c, Key{35, "arm64-v8a", strings.Repeat("a", 64), strings.Repeat("b", 64), 1, 256}, fixture()
}

func TestIndependentDisksAndEviction(t *testing.T) {
	c, k, g := setup(t)
	ctx := t.Context()
	l, err := c.Acquire(ctx, k, g)
	must(t, err)
	defer l.Close()
	for path, mode := range map[string]os.FileMode{"": 0500, diskName: 0400, receiptName: 0400} {
		st, err := os.Lstat(filepath.Join(c.dir, k.ID(), path))
		must(t, err)
		if st.Mode().Perm() != mode {
			t.Fatalf("unsealed %q: %v", path, st.Mode())
		}
	}
	base, err := l.disk.Stat()
	must(t, err)
	a, b := t.TempDir(), t.TempDir()
	files := []os.FileInfo{base}
	for _, dir := range []string{a, b} {
		out, err := os.Open(dir)
		must(t, err)
		eligible, err := l.ops.canClone(l.disk, out)
		must(t, err)
		must(t, out.Close())
		method, err := l.Derive(ctx, dir, 0)
		must(t, err)
		if eligible && method != l.ops.cloneMethod || !eligible && method != Copy {
			t.Fatalf("unexpected disk method %s (eligible %t)", method, eligible)
		}
		info, err := os.Stat(filepath.Join(dir, diskName))
		must(t, err)
		if info.Size() != dataSize || info.Mode().Perm() != 0600 {
			t.Fatal(info)
		}
		for _, prev := range files {
			if os.SameFile(info, prev) {
				t.Fatal("shared disk inode")
			}
		}
		files = append(files, info)
		t.Logf("disk %s, inode %d, size %d", method, info.Sys().(*syscall.Stat_t).Ino, info.Size())
	}
	if _, err = l.Derive(ctx, a, 0); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote existing instance", err)
	}
	disk, err := os.OpenFile(filepath.Join(a, diskName), os.O_RDWR, 0)
	must(t, err)
	_, err = disk.WriteAt([]byte("mine"), dataSize-4)
	must(t, err)
	must(t, disk.Close())
	check := func(f *os.File) {
		buf := make([]byte, 4)
		_, err := f.ReadAt(buf, dataSize-4)
		must(t, err)
		if string(buf) != "last" {
			t.Fatal("mutated another disk")
		}
	}
	check(l.disk)
	removed, err := c.Collect(ctx, 2, 0)
	must(t, err)
	if len(removed) != 0 {
		t.Fatal("removed leased baseline")
	}
	must(t, l.Close())
	if _, err = l.Derive(ctx, b, 0); !errors.Is(err, os.ErrClosed) {
		t.Fatal("used closed lease")
	}
	l2, err := c.Acquire(ctx, k, g)
	must(t, err)
	must(t, l2.Close())
	if g.builds.Load() != 1 {
		t.Fatal("cache miss")
	}
	removed, err = c.Collect(ctx, 2, 0)
	must(t, err)
	if len(removed) != 1 || removed[0] != k.ID() {
		t.Fatal(removed)
	}
	f, err := os.Open(filepath.Join(b, diskName))
	must(t, err)
	defer f.Close()
	check(f)
}

func TestEvictionConflictRestoresSealedDirectory(t *testing.T) {
	c, k, g := setup(t)
	ctx := t.Context()
	l, err := c.Acquire(ctx, k, g)
	must(t, err)
	must(t, l.Close())
	// A failed exclusive rename must not make the live entry writable.
	dir := filepath.Join(c.dir, k.ID())
	occupied := filepath.Join(c.dir, ".occupied")
	must(t, os.Mkdir(occupied, 0700))
	if err := moveForEviction(dir, occupied); !errors.Is(err, os.ErrExist) {
		t.Fatal("expected rename conflict", err)
	}
	st, err := os.Lstat(dir)
	must(t, err)
	if st.Mode().Perm() != 0500 {
		t.Fatal(st.Mode())
	}
	l, err = c.Acquire(ctx, k, g)
	must(t, err)
	must(t, l.Close())
	if g.builds.Load() != 1 {
		t.Fatal("discarded the original entry")
	}
}

func TestOnlyCapabilityErrorsMayCopy(t *testing.T) {
	c, k, g := setup(t)
	ctx := t.Context()
	l, err := c.Acquire(ctx, k, g)
	must(t, err)
	defer l.Close()
	for _, tc := range []struct {
		name          string
		other         bool
		cloneErr      error
		free          uint64
		copyErr, want error
	}{
		{"cross-volume", true, nil, dataSize + 1, nil, nil},
		{"exdev", false, syscall.EXDEV, dataSize + 1, nil, nil},
		{"unsupported", false, syscall.ENOTSUP, dataSize + 1, nil, nil},
		{"operation-unsupported", false, syscall.EOPNOTSUPP, dataSize + 1, nil, nil},
		{"before-copy", true, nil, 1, nil, syscall.ENOSPC},
		{"mid-copy", true, nil, dataSize + 1, syscall.ENOSPC, syscall.ENOSPC},
		{"permission", false, syscall.EACCES, dataSize + 1, nil, syscall.EACCES},
		{"clone-space", false, syscall.ENOSPC, dataSize + 1, nil, syscall.ENOSPC},
		{"io", false, syscall.EIO, dataSize + 1, nil, syscall.EIO},
		{"invalid", false, syscall.EINVAL, dataSize + 1, nil, syscall.EINVAL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			l.ops.volumes = func(*os.File, *os.File) (bool, error) { return !tc.other, nil }
			l.ops.clone = func(int, int, string) error {
				if tc.other {
					t.Fatal("tried cross-volume clone")
				}
				return tc.cloneErr
			}
			l.ops.free = func(*os.File) (uint64, error) {
				if !tc.other && tc.cloneErr != syscall.EXDEV && tc.cloneErr != syscall.ENOTSUP && tc.cloneErr != syscall.EOPNOTSUPP {
					t.Fatal("unexpected fallback")
				}
				return tc.free, nil
			}
			l.ops.copy = func(ctx context.Context, src, dst *os.File, n int64) error {
				if tc.free <= 1 {
					t.Fatal("started copy without headroom")
				}
				if tc.copyErr != nil {
					_, err := dst.Write([]byte("partial"))
					must(t, err)
					return tc.copyErr
				}
				return copyRaw(ctx, src, dst, n)
			}
			method, err := l.Derive(ctx, dir, 1)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			files, err := os.ReadDir(dir)
			must(t, err)
			if tc.want == nil {
				if method != Copy || len(files) != 1 || files[0].Name() != diskName {
					t.Fatal(method, files)
				}
			} else if len(files) != 0 {
				t.Fatal("staging leak", files)
			}
		})
	}
}

func TestIsolationAndDiskIntegrity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		corrupt func(*guest)
	}{
		{"rejected audit", func(g *guest) { g.auditErr = ErrIsolation }},
		{"symlink", func(g *guest) { g.prepare = func(path string) error { return os.Symlink("other", path) } }},
		{"qcow2", func(g *guest) {
			g.prepare = func(path string) error {
				image := make([]byte, 4096)
				copy(image, "QFI\xfb")
				copy(image[1080:], "\x53\xef")
				return os.WriteFile(path, image, 0600)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, k, g := setup(t)
			tc.corrupt(g)
			if _, err := c.Acquire(t.Context(), k, g); !errors.Is(err, ErrIsolation) {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(c.dir)
			must(t, err)
			if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".lock") {
				t.Fatal("failed build leaked", entries)
			}
		})
	}
	c, k, g := setup(t)
	l, err := c.Acquire(t.Context(), k, g)
	must(t, err)
	must(t, l.Close())
	g.auditErr = ErrIsolation
	if _, err = c.Acquire(t.Context(), k, g); !errors.Is(err, ErrIsolation) {
		t.Fatal("accepted stale proof", err)
	}
	g.auditErr = nil
	disk := filepath.Join(c.dir, k.ID(), diskName)
	must(t, os.Chmod(disk, 0600))
	f, err := os.OpenFile(disk, os.O_RDWR, 0)
	must(t, err)
	_, err = f.WriteAt([]byte("new"), 8192)
	must(t, err)
	must(t, f.Chmod(0400))
	must(t, f.Close())
	if _, err = c.Acquire(t.Context(), k, g); !errors.Is(err, ErrChanged) {
		t.Fatal("tampering", err)
	}
}

func TestOneBuildAndGCUnderLease(t *testing.T) {
	c, k, g := setup(t)
	ctx := t.Context()
	var group sync.WaitGroup
	for range 6 {
		group.Go(func() {
			l, err := c.Acquire(ctx, k, g)
			if err != nil {
				t.Error(err)
				return
			}
			if err = l.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if g.builds.Load() != 1 {
		t.Fatal("multiple builds")
	}
	l, err := c.Acquire(ctx, k, g)
	must(t, err)
	defer l.Close()
	entered, resume := make(chan struct{}), make(chan struct{})
	l.ops.volumes = func(*os.File, *os.File) (bool, error) { return false, nil }
	l.ops.copy = func(ctx context.Context, src, dst *os.File, size int64) error {
		close(entered)
		<-resume
		return copyRaw(ctx, src, dst, size)
	}
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() { _, err := l.Derive(ctx, dir, 0); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("no copy")
	}
	removed, err := c.Collect(ctx, 1, 0)
	close(resume)
	must(t, err)
	must(t, <-done)
	if len(removed) != 0 {
		t.Fatal("collected active copy")
	}
	must(t, l.Close())
}

func TestVersionAndLRU(t *testing.T) {
	c, k, g := setup(t)
	keys := []Key{k, k, k, k}
	keys[0].Init = 3
	keys[1].Init = 1
	keys[2].Init = 2
	keys[3].Init = 2
	keys[3].Core = strings.Repeat("c", 64)
	for i, key := range keys {
		l, err := c.Acquire(t.Context(), key, g)
		must(t, err)
		must(t, l.Close())
		when := time.Unix(int64(100+i), 0)
		must(t, os.Chtimes(filepath.Join(c.dir, key.ID()+".lock"), when, when))
	}
	removed, err := c.Collect(t.Context(), 2, 1)
	must(t, err)
	if len(removed) != 2 || removed[0] != keys[1].ID() || removed[1] != keys[2].ID() {
		t.Fatal(removed)
	}
	for _, key := range []Key{keys[0], keys[3]} {
		if _, err = os.Stat(filepath.Join(c.dir, key.ID())); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConcurrentMissReturnsSharedLeases(t *testing.T) {
	c, k, g := setup(t)
	k.ABI = "x86_64" // Generic raw disk providers choose their own ABI.
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	type result struct {
		l   *Lease
		err error
	}
	out := make(chan result, 4)
	for range 4 {
		go func() { l, err := c.Acquire(ctx, k, g); out <- result{l, err} }()
	}
	for range 4 {
		got := <-out
		must(t, got.err)
		defer got.l.Close()
	}
	if g.builds.Load() != 1 {
		t.Fatal("duplicate builds", g.builds.Load())
	}
}

func TestRecoverAfterPublishBeforeSeal(t *testing.T) {
	c, k, g := setup(t)
	l, err := c.Acquire(t.Context(), k, g)
	must(t, err)
	must(t, l.Close())
	dir := filepath.Join(c.dir, k.ID())
	must(t, os.Chmod(dir, 0700))
	g.auditErr = ErrIsolation
	if _, err = c.Acquire(t.Context(), k, g); !errors.Is(err, ErrIsolation) {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("sealed unaudited disk")
	}
	g.auditErr = nil
	l, err = c.Acquire(t.Context(), k, g)
	must(t, err)
	must(t, l.Close())
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0500 || g.builds.Load() != 1 {
		t.Fatal(info, err)
	}
}

func TestDeriveChecksNameBeforeCloneOrCopy(t *testing.T) {
	c, k, g := setup(t)
	l, err := c.Acquire(t.Context(), k, g)
	must(t, err)
	defer l.Close()
	dir := t.TempDir()
	must(t, os.Symlink("missing", filepath.Join(dir, diskName)))
	l.ops.volumes = func(*os.File, *os.File) (bool, error) {
		t.Fatal("checked volumes before rejecting existing destination")
		return false, nil
	}
	if _, err = l.Derive(t.Context(), dir, 0); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
}

func TestSparseCopyNeedsOnlyWrittenPagesAndReserve(t *testing.T) {
	c, k, g := setup(t)
	l, err := c.Acquire(t.Context(), k, g)
	must(t, err)
	defer l.Close()
	dir := t.TempDir()
	l.ops.volumes = nil
	l.ops.free = func(*os.File) (uint64, error) { return 2 << 20, nil }
	if _, err = l.Derive(t.Context(), dir, 1<<20); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, diskName))
	must(t, err)
	if bytes := st.Sys().(*syscall.Stat_t).Blocks * 512; bytes >= 2<<20 {
		t.Fatal("expanded sparse image", bytes)
	}
}
