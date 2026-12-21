//go:build darwin && arm64 && cgo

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

	"modavd/internal/macos"
)

var (
	ErrTemplate  = errors.New("template initialization failed")
	ErrIsolation = errors.New("template isolation unproven")
	ErrChanged   = errors.New("baseline content changed")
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
	return k.API > 0 && k.ABI == "arm64-v8a" && sha.MatchString(k.Core) && sha.MatchString(k.System) && k.Init > 0 && k.DataGB > 0 && k.DataGB <= 512
}

func (k Key) ID() string {
	b, _ := json.Marshal(k)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Every positive finding must come from the workspace builder. The absence
// of a probe is not evidence of absence. GSF is optional on non-Google images.
type Isolation struct {
	Booted, ARTComplete, Stopped, NoAccounts, NoSnapshots, NoGuestADBKeys bool
	NoDeviceIDs, NoAndroidIDs, NoReusableKeys, NoGSFID                    bool
	WithoutGSF                                                            bool
}

func (i Isolation) verified() bool {
	return i.Booted && i.ARTComplete && i.Stopped && i.NoAccounts && i.NoSnapshots && i.NoGuestADBKeys &&
		i.NoDeviceIDs && i.NoAndroidIDs && i.NoReusableKeys && (i.NoGSFID != i.WithoutGSF)
}

// Guest builds in its own disposable environment and exports a single raw
// disk to a fresh staging path. Audit must inspect the stopped image, even
// on cache hits. It may not accept assertions from a stored JSON receipt.
// Use ErrTemplate only for guest setup failures, ErrIsolation for inconclusive
// evidence. Capacity, permissions, cancellation and I/O are hard failures.
type Guest interface {
	Build(context.Context, Key, string) (string, error)
	Audit(context.Context, Key, Image) (Isolation, error)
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
	if !singleFile(info) || info.Mode().Perm() != mode {
		return nil, ErrIsolation
	}
	return info, nil
}

// Lock files live outside removable trees. Derivations take shared leases,
// builds and eviction take exclusive leases on the same persistent inode.
func (c *Cache) lock(ctx context.Context, id string, how int, wait bool) (*os.File, error) {
	p := filepath.Join(c.dir, id+".lock")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			break
		}
		err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			var info, current os.FileInfo
			info, err = checkFile(f, 0600)
			if err == nil {
				current, err = os.Lstat(p)
				if err == nil && os.SameFile(info, current) {
					return f, nil
				}
				if err == nil {
					err = ErrChanged
				}
			}
			break
		}
		if !wait || !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	f.Close()
	return nil, err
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
	isolated, err := g.Audit(ctx, k, image)
	if err != nil {
		return receipt{}, err
	}
	if !isolated.verified() {
		return receipt{}, ErrIsolation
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

func (c *Cache) build(ctx context.Context, k Key, g Guest) error {
	tmp, err := os.MkdirTemp(c.dir, ".building-")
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
	if !singleFile(info) {
		return ErrIsolation
	}
	if err = f.Chmod(0400); err != nil {
		return err
	}
	seal, err := inspect(ctx, f, k, g, proof)
	if err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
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
		err = rec.Sync()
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
	if err = macos.RenameNoReplace(tmp, final); err != nil {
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
			return errors.Join(err, restore)
		}
		if undo := macos.RenameNoReplace(final, staging); undo != nil {
			return errors.Join(err, undo, tree.Chmod(0500))
		}
		tmp = staging
		return errors.Join(err, syncDir(c.dir))
	}
	return syncDir(c.dir)
}

func readReceipt(dir string) (receipt, error) {
	var r receipt
	if err := validLayout(dir, 2); err != nil {
		return r, err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return r, err
	}
	if st.Mode().Perm() != 0500 {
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

func (c *Cache) Acquire(ctx context.Context, k Key, g Guest) (*Lease, error) {
	if !k.valid() {
		return nil, syscall.EINVAL
	}
	if g == nil {
		return nil, ErrIsolation
	}
	id := k.ID()
	dir := filepath.Join(c.dir, id)
	lock, err := c.lock(ctx, id, syscall.LOCK_SH, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		if lock != nil {
			_ = lock.Close()
		}
	}()
	if _, err = os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		_ = lock.Close()
		lock, err = c.lock(ctx, id, syscall.LOCK_EX, true)
		if err != nil {
			return nil, err
		}
		if _, err = os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			if err = c.build(ctx, k, g); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		// Keep this exclusive lease through the first derivation. Converting
		// flock modes can briefly drop the lock and allow an eviction.
	} else if err != nil {
		return nil, err
	}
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
	actual, err := inspect(ctx, disk, k, g, seal.Proof)
	if err != nil {
		return nil, err
	}
	if seal != actual {
		return nil, ErrChanged
	}
	now := time.Now()
	if err = os.Chtimes(lock.Name(), now, now); err != nil {
		return nil, fmt.Errorf("record baseline use: %w", err)
	}
	l := &Lease{lock: lock, disk: disk, seal: seal, ops: c.ops}
	lock, disk = nil, nil
	return l, nil
}
