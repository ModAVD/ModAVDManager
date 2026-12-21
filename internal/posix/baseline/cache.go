//go:build darwin || linux

// Package baseline owns the read-only, disposable disk cache of one native
// workspace. It does not accept portable AVDs, snapshots or user disk paths.
package baseline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"modavd/internal/posix"
)

var (
	ErrTemplate  = errors.New("template initialization failed")
	ErrIsolation = errors.New("template isolation unproven")
	ErrChanged   = errors.New("baseline content changed")
	abi          = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$")
	sha          = regexp.MustCompile("^[a-f0-9]{64}$")
)

// Key includes the signed Core identity, not just its display version. A
// system-image revision or a different initial disk layout gets a new key.
type Key struct {
	API    int    `json:"api"`
	ABI    string `json:"abi"`
	Core   string `json:"core_id"`
	System string `json:"system_sha256"`
	Init   int    `json:"init_version"`
	DataGB int    `json:"data_gb"`
}

func (k Key) valid() bool {
	return k.API > 0 && abi.MatchString(k.ABI) && sha.MatchString(k.Core) && sha.MatchString(k.System) && k.Init > 0 && k.DataGB > 0 && k.DataGB <= 512
}

func (k Key) ID() string {
	b, _ := json.Marshal(k)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Guest builds in its own disposable environment and exports a single raw
// disk to a fresh staging path. Audit must inspect the stopped image, even
// on cache hits. It may not accept assertions from a stored JSON receipt.
// Use ErrTemplate only for guest setup failures, ErrIsolation for inconclusive
// evidence. Capacity, permissions, cancellation and I/O are hard failures.
type Guest interface {
	Build(context.Context, Key, string) (string, error)
	Audit(context.Context, Key, Image) error
}

// Image combines an immutable view and freshly measured digest with the
// builder's untrusted proof. The guest verifies that proof before reuse.
type Image struct {
	io.ReaderAt
	Size          int64
	Digest, Proof string
}

type receipt struct {
	Schema int    `json:"schema_version"`
	Key    Key    `json:"key"`
	Bytes  int64  `json:"bytes"`
	Digest string `json:"disk_sha256"`
	Proof  string `json:"proof,omitempty"`
}

const receiptName = "sealed.json"

type Cache struct {
	dir string
	ops diskOps
}

func Open(workspace string) (*Cache, error) {
	if !filepath.IsAbs(workspace) {
		return nil, syscall.EINVAL
	}
	real, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, err
	}
	root, err := openDir(real)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir := filepath.Join(real, ".bases")
	if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	base, err := openDir(dir)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	return &Cache{dir: dir, ops: nativeDiskOps()}, nil
}

func checkFile(f *os.File, mode os.FileMode) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !posix.OwnedFile(info) || info.Mode().Perm() != mode {
		return nil, ErrIsolation
	}
	return info, nil
}

// Lock files live outside removable trees. Derivations take shared leases,
// builds and eviction take exclusive leases on the same inode.
func (c *Cache) lock(ctx context.Context, id string, how int, wait bool) (*os.File, error) {
	p := filepath.Join(c.dir, id+".lock")
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
		if err != nil {
			return nil, err
		}
		err = posix.LockFile(ctx, f, how, wait)
		if err == nil {
			_, err = checkFile(f, 0600)
		}
		if err == nil {
			return f, nil
		}
		// GC can unlink an idle name while an opener waits on its old
		// descriptor. Never use the stale lock or unlink a replacement.
		info, statErr := f.Stat()
		f.Close()
		if statErr == nil && info.Sys().(*syscall.Stat_t).Nlink == 0 && (errors.Is(err, syscall.ESTALE) || errors.Is(err, os.ErrNotExist)) {
			continue
		}
		if errors.Is(err, syscall.ESTALE) {
			return nil, ErrChanged
		}
		return nil, err
	}
}

func syncDir(dir string) error {
	f, err := openDir(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func validLayout(dir string, n int) error {
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0022 != 0 {
		return ErrIsolation
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != n {
		return ErrIsolation
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || (entry.Name() != diskName && (n != 2 || entry.Name() != receiptName)) {
			return ErrIsolation
		}
	}
	return nil
}

// Only self-contained raw ext4 images can enter this cache. In particular a
// qcow2 header is rejected even if the file is named userdata-qemu.img.
func inspect(ctx context.Context, f *os.File, k Key, g Guest, proof string) (receipt, error) {
	info, err := checkFile(f, 0400)
	if err != nil {
		return receipt{}, err
	}
	if info.Size() < 4096 || info.Size() > int64(k.DataGB)<<30 {
		return receipt{}, ErrIsolation
	}
	var header [1082]byte
	if _, err = f.ReadAt(header[:], 0); err != nil {
		return receipt{}, err
	}
	if bytes.Equal(header[:4], []byte("QFI\xfb")) || header[1080] != 0x53 || header[1081] != 0xef {
		return receipt{}, ErrIsolation
	}
	sum, err := fingerprint(ctx, f, info.Size())
	if err != nil {
		return receipt{}, err
	}
	image := Image{io.NewSectionReader(f, 0, info.Size()), info.Size(), sum, proof}
	if err := g.Audit(ctx, k, image); err != nil {
		return receipt{}, err
	}
	after, err := checkFile(f, 0400)
	if err != nil {
		return receipt{}, err
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return receipt{}, ErrChanged
	}
	return receipt{1, k, info.Size(), sum, proof}, nil
}

// A returning builder can reuse its audit only while the descriptor's
// identity, size, change time and receipt still match after relocking.
type verifiedDisk struct {
	seal     receipt
	dev, ino uint64
	changed  unix.Timespec
}

func stamp(f *os.File, r receipt) (verifiedDisk, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return verifiedDisk{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Geteuid()) ||
		st.Size != r.Bytes || st.Nlink != 1 || st.Mode&07777 != 0400 {
		return verifiedDisk{}, ErrChanged
	}
	return verifiedDisk{r, uint64(st.Dev), uint64(st.Ino), st.Ctim}, nil
}

func (c *Cache) build(ctx context.Context, k Key, g Guest, fresh *verifiedDisk) error {
	tmp, err := os.MkdirTemp(c.dir, ".building-"+k.ID()+"-")
	if err != nil {
		return err
	}
	defer func() {
		if tmp != "" {
			_ = os.RemoveAll(tmp)
		}
	}()
	path := filepath.Join(tmp, diskName)
	proof, err := g.Build(ctx, k, path)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = validLayout(tmp, 1); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !posix.OwnedFile(info) {
		return ErrIsolation
	}
	if err = f.Chmod(0400); err != nil {
		return err
	}
	before, err := stamp(f, receipt{Bytes: info.Size()})
	if err != nil {
		return err
	}
	seal, err := inspect(ctx, f, k, g, proof)
	if err != nil {
		return err
	}
	if err = posix.SyncFile(f); err != nil {
		return err
	}
	b, err := json.Marshal(seal)
	if err != nil {
		return err
	}
	rec, err := os.OpenFile(filepath.Join(tmp, receiptName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return err
	}
	if _, err = rec.Write(b); err == nil {
		err = posix.SyncFile(rec)
	}
	if err = errors.Join(err, rec.Close()); err != nil {
		return err
	}
	if err = validLayout(tmp, 2); err != nil {
		return err
	}
	// macOS can require write permission on a directory being renamed.
	// Keep the exclusive lease until the final directory is sealed. Both
	// files are already read-only. Use the same descriptor across rename.
	tree, err := openDir(tmp)
	if err != nil {
		return err
	}
	defer tree.Close()
	if err = tree.Sync(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	final := filepath.Join(c.dir, k.ID())
	if err = renameNoReplace(tmp, final); err != nil {
		return err
	}
	staging := tmp
	tmp = ""
	if err = tree.Chmod(0500); err == nil {
		err = tree.Sync()
	}
	if err != nil {
		// Never recursively clean up a live name. Withdraw only into our
		// own, previously vacated staging slot without replacing anything.
		if restore := tree.Chmod(0700); restore != nil {
			return errors.Join(err, restore, tree.Sync(), syncDir(c.dir))
		}
		if undo := renameNoReplace(final, staging); undo != nil {
			return errors.Join(err, undo, tree.Chmod(0500), tree.Sync(), syncDir(c.dir))
		}
		tmp = staging
		return errors.Join(err, syncDir(c.dir))
	}
	if err = syncDir(c.dir); err != nil {
		return err
	}
	before.seal = seal
	*fresh = before
	return nil
}

func readReceipt(dir string) (receipt, error) { return readReceiptMode(dir, 0500) }

func readReceiptMode(dir string, mode os.FileMode) (receipt, error) {
	var r receipt
	if err := validLayout(dir, 2); err != nil {
		return r, err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return r, err
	}
	if st.Mode().Perm() != mode {
		return r, ErrIsolation
	}
	f, err := os.OpenFile(filepath.Join(dir, receiptName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return r, err
	}
	defer f.Close()
	info, err := checkFile(f, 0400)
	if err != nil {
		return r, err
	}
	if info.Size() > 4096 {
		return r, ErrIsolation
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return r, err
	}
	if json.Unmarshal(b, &r) != nil || r.Schema != 1 || !r.Key.valid() || r.Key.ID() != filepath.Base(dir) || r.Bytes <= 0 || !sha.MatchString(r.Digest) {
		return r, ErrIsolation
	}
	canonical, err := json.Marshal(r)
	if err != nil || !bytes.Equal(b, canonical) {
		return r, ErrIsolation
	}
	return r, nil
}

type Lease struct {
	mu         sync.Mutex
	lock, disk *os.File
	seal       receipt
	ops        diskOps
}

func (l *Lease) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lock == nil {
		return nil
	}
	err := errors.Join(l.disk.Close(), l.lock.Close())
	l.disk, l.lock = nil, nil
	return err
}

// Derive is valid until Close. Once it returns the instance has no backing
// dependency on the lease or the cache. Only a fresh AVD directory is valid.
func (l *Lease) Derive(ctx context.Context, target string, reserve uint64) (Method, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lock == nil {
		return "", os.ErrClosed
	}
	if !filepath.IsAbs(target) {
		return "", syscall.EINVAL
	}
	return l.ops.derive(ctx, l.disk, l.seal, target, reserve)
}

// If a process died between rename and chmod, finish only after a full
// audit under the same exclusive lock. A failed audit leaves the tree alone.
func (c *Cache) prepare(ctx context.Context, k Key, g Guest, fresh *verifiedDisk) error {
	dir := filepath.Join(c.dir, k.ID())
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return c.build(ctx, k, g, fresh)
	}
	if err != nil {
		return err
	}
	if info.Mode().Perm() != 0700 {
		return nil
	}
	tree, err := openDir(dir)
	if err != nil {
		return err
	}
	defer tree.Close()
	r, err := readReceiptMode(dir, 0700)
	if err != nil {
		return err
	}
	if r.Key != k {
		return ErrChanged
	}
	disk, err := os.OpenFile(filepath.Join(dir, diskName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer disk.Close()
	before, err := stamp(disk, r)
	if err != nil {
		return err
	}
	actual, err := inspect(ctx, disk, k, g, r.Proof)
	if err != nil {
		return err
	}
	if r != actual {
		return ErrChanged
	}
	if err = tree.Chmod(0500); err != nil {
		return err
	}
	if err = tree.Sync(); err != nil {
		return err
	}
	*fresh = before
	return syncDir(c.dir)
}

// Never hold an exclusive lease while deriving. On a miss a single
// builder publishes under LOCK_EX. Everyone, including that builder,
// reacquires LOCK_SH and rechecks the path in case GC won the gap.
func (c *Cache) shared(ctx context.Context, k Key, g Guest, fresh *verifiedDisk) (*os.File, error) {
	id := k.ID()
	dir := filepath.Join(c.dir, id)
	for {
		lock, err := c.lock(ctx, id, syscall.LOCK_SH, true)
		if err != nil {
			return nil, err
		}
		info, err := os.Lstat(dir)
		if err == nil && (!info.IsDir() || info.Mode().Perm() != 0700) {
			return lock, nil
		}
		if e := lock.Close(); e != nil {
			return nil, e
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		lock, err = c.lock(ctx, id, syscall.LOCK_EX, false)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(25 * time.Millisecond):
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		err = errors.Join(c.prepare(ctx, k, g, fresh), lock.Close())
		if err != nil {
			return nil, err
		}
	}
}

func (c *Cache) Acquire(ctx context.Context, k Key, g Guest) (*Lease, error) {
	if !k.valid() {
		return nil, syscall.EINVAL
	}
	if g == nil {
		return nil, ErrIsolation
	}
	id := k.ID()
	dir := filepath.Join(c.dir, id)
	var fresh verifiedDisk
	lock, err := c.shared(ctx, k, g, &fresh)
	if err != nil {
		return nil, err
	}
	defer func() {
		if lock != nil {
			_ = lock.Close()
		}
	}()
	seal, err := readReceipt(dir)
	if err != nil {
		return nil, err
	}
	if seal.Key != k {
		return nil, ErrChanged
	}
	disk, err := os.OpenFile(filepath.Join(dir, diskName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if disk != nil {
			_ = disk.Close()
		}
	}()
	current, err := stamp(disk, seal)
	if err != nil {
		return nil, err
	}
	if current != fresh {
		actual, err := inspect(ctx, disk, k, g, seal.Proof)
		if err != nil {
			return nil, err
		}
		if seal != actual {
			return nil, ErrChanged
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := unix.NsecToTimeval(time.Now().UnixNano())
	if err = unix.Futimes(int(lock.Fd()), []unix.Timeval{now, now}); err != nil {
		return nil, fmt.Errorf("record baseline use: %w", err)
	}
	l := &Lease{lock: lock, disk: disk, seal: seal, ops: c.ops}
	lock, disk = nil, nil
	return l, nil
}
