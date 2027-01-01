package sharedisk

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/emu/contract"
	"modavd/internal/emu/disk"
	"modavd/internal/errs"
	"modavd/internal/root"
)

const (
	poolName = contract.SharedDiskPool
	// Marker prevents an engine from silently re-creating a lost overlay.
	Marker      = ".modavd-shared.ref"
	objectImage = "data.qcow2"
	objectIndex = "blocks.idx"
	objectMeta  = "object.json"
)

func validID(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func backing(id string) string { return "../" + poolName + "/" + id + "/" + objectImage }

// Backing returns the canonical relative name for an object verified by Current.
func Backing(id string) string {
	if !validID(id) {
		return ""
	}
	return backing(id)
}

// Parse only the exact relative names written by this package. Never turn an
// arbitrary backing-file string into a path for the object collector.
func ObjectID(name string) string {
	p := strings.Split(name, "/")
	if len(p) == 4 && validID(p[2]) && name == backing(p[2]) {
		return p[2]
	}
	return ""
}

type imageHeader struct {
	size int64
	base string
}

// Inspect the first cluster before invoking qemu-img. In particular a local
// disk may not tell the tool to open a third-party path or external data file.
func header(path string) (imageHeader, error) {
	return readHeader(path, true)
}

// Live images may have dirty bits and unrelated images may have internal
// snapshots. Only offline transformations require a clean supported image.
func readHeader(path string, strict bool) (imageHeader, error) {
	var result imageHeader
	f, err := root.OpenShared(path)
	if err != nil {
		return result, err
	}
	defer f.Close()
	var h [104]byte
	if _, err = io.ReadFull(f, h[:]); err != nil {
		return result, err
	}
	be := binary.BigEndian
	version := be.Uint32(h[4:])
	bits := be.Uint32(h[20:])
	size := be.Uint64(h[24:])
	if string(h[:4]) != "QFI\xfb" || version < 2 || version > 3 || bits < 9 || bits > 21 || size == 0 || size > maxDisk ||
		strict && (be.Uint32(h[32:]) != 0 || be.Uint32(h[60:]) != 0 || version == 3 && be.Uint64(h[72:]) != 0) {
		return result, errors.New("unsupported, dirty or damaged qcow2 header")
	}
	result.size = int64(size)
	off, n := be.Uint64(h[8:]), be.Uint32(h[16:])
	if off == 0 && n == 0 {
		return result, nil
	}
	if off < 72 || off >= 1<<bits || n == 0 || n > 4096 || off+uint64(n) > 1<<bits {
		return result, errors.New("invalid qcow2 backing header")
	}
	name := make([]byte, n)
	if _, err = f.ReadAt(name, int64(off)); err != nil {
		return result, err
	}
	result.base = string(name)
	return result, nil
}

func regular(path string) (os.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || !singleFile(path, fi) {
		return nil, fmt.Errorf("not an independent regular file: %s", path)
	}
	return fi, nil
}

func directory(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("not a local directory: %s", path)
	}
	return nil
}

func unchanged(path string, before os.FileInfo) error {
	now, err := regular(path)
	if err != nil {
		return err
	}
	if !os.SameFile(before, now) || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("file changed: %s", path)
	}
	return nil
}

type object struct {
	ID           string `json:"id"`
	Virtual      int64  `json:"virtual_bytes"`
	Length       int64  `json:"image_length"`
	Modified     int64  `json:"image_modified_ns"`
	Blocks       int    `json:"blocks"`
	Content      string `json:"content_id,omitempty"`
	Seed         string `json:"seed,omitempty"`
	SeedLength   int64  `json:"seed_length,omitempty"`
	SeedModified int64  `json:"seed_modified_ns,omitempty"`
	dir          string
}

func (o object) path(name string) string { return filepath.Join(o.dir, name) }
func (o object) imageBytes() (int64, error) {
	n, err := allocated(o.path(objectImage))
	if err != nil || o.Seed == "" {
		return n, err
	}
	seed, err := allocated(o.path(o.Seed))
	return n + seed, err
}

func (o object) estimate() (int64, error) {
	if o.checksum() == "" {
		// A snapshot's raw seed can have hundreds of GiB of holes.
		return o.imageBytes()
	}
	return int64(o.Blocks) * cluster, nil
}

func (o object) indexSize() int64 { return headerBytes + int64(o.Blocks)*recordBytes }

func inspect(parent, id string) (object, error) {
	return inspectForSeal(parent, id, fileStamp{})
}

var (
	errAttributes = errors.New("shared disk timestamp or read-only attribute changed")
	errNoBaseline = errors.New("unindexed snapshot timestamp or read-only attribute changed")
)

// Only a matching interrupted transaction may have an unsealed snapshot.
func inspectForSeal(parent, id string, pending fileStamp) (object, error) {
	var obj object
	if !validID(id) {
		return obj, errors.New("invalid object ID")
	}
	pool := filepath.Join(parent, poolName)
	if err := directory(pool); err != nil {
		return obj, err
	}
	obj.dir = filepath.Join(pool, id)
	if err := directory(obj.dir); err != nil {
		return obj, err
	}
	meta := obj.path(objectMeta)
	st, err := regular(meta)
	if err != nil {
		return obj, err
	}
	if st.Size() > 4096 {
		return obj, errors.New("oversize object metadata")
	}
	data, err := root.ReadFileShared(meta)
	if err != nil {
		return obj, err
	}
	if err = json.Unmarshal(data, &obj); err != nil {
		return obj, err
	}
	if obj.ID != id || obj.Virtual <= 0 || obj.Virtual > maxDisk || obj.Virtual%cluster != 0 || obj.Blocks < 0 || int64(obj.Blocks) > obj.Virtual/cluster {
		return obj, errors.New("invalid object metadata")
	}
	dataPath := obj.path(objectImage)
	fi, err := regular(dataPath)
	if err != nil {
		return obj, err
	}
	if pending.Number != 0 {
		if stamp(dataPath, fi) != pending || obj.Seed == "" {
			return obj, errors.New("unexpected snapshot identity")
		}
	}
	if fi.Size() != obj.Length {
		return obj, errors.New("shared image changed")
	}
	// A restored archive can lose precision or permissions. Report this
	// separately only after all structural and length checks have passed.
	changed := pending.Number == 0 && fi.Mode().Perm()&0222 != 0 || fi.ModTime().UnixNano() != obj.Modified
	h, err := header(dataPath)
	if err != nil {
		return obj, err
	}
	if h.size != obj.Virtual || h.base != obj.Seed {
		return obj, errors.New("invalid shared image")
	}
	if obj.Seed != "" {
		if !validSeed(obj.Seed) {
			return obj, errors.New("invalid snapshot seed")
		}
		seed := obj.path(obj.Seed)
		st, err := regular(seed)
		if err != nil {
			return obj, err
		}
		if st.Size() != obj.SeedLength {
			return obj, errors.New("snapshot seed changed")
		}
		changed = changed || st.Mode().Perm()&0222 != 0 || st.ModTime().UnixNano() != obj.SeedModified
		if _, err = localFormat(seed); err != nil {
			return obj, err
		}
		if obj.Content == "" && obj.Blocks == 0 {
			if changed {
				return obj, errNoBaseline
			}
			return obj, nil
		}
		if !validID(obj.Content) {
			return obj, errors.New("invalid snapshot checksum")
		}
	}
	idx, err := regular(obj.path(objectIndex))
	if err != nil {
		return obj, err
	}
	if idx.Size() != obj.indexSize() {
		return obj, errors.New("index size mismatch")
	}
	if changed {
		return obj, errAttributes
	}
	return obj, nil
}

func broken(err error) error {
	e := errs.Wrap(errs.PrecheckFailed, err, fmt.Sprintf("无法确认共享数据盘完整，已停止操作（%v）", err))
	switch err {
	case errAttributes:
		return e.WithAdvice("如果刚恢复了备份，请先关闭相关实例，再运行 modavd disk <i> verify-shared 校验共享盘")
	case errNoBaseline:
		return e.WithAdvice("共享盘尚无校验基准，请从原盘重新备份并完整恢复，保留纳秒级修改时间和只读属性")
	}
	return e.WithAdvice("请保留所有实例，从完整备份恢复 avd 下的 .modavd-shared 和对应实例目录")
}

func marker(dir string) (string, error) {
	path := filepath.Join(dir, Marker)
	st, err := regular(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if st.Size() != 64 {
		return "", errors.New("invalid shared disk marker")
	}
	data, err := root.ReadFileShared(path)
	if err != nil {
		return "", err
	}
	if !validID(string(data)) {
		return "", errors.New("invalid shared disk ID")
	}
	return string(data), nil
}

func mark(dir, id string) error {
	if !validID(id) {
		return errors.New("invalid shared disk ID")
	}
	return publishRecord(dir, Marker, []byte(id))
}

// Current is the launch fast path. No directory walks, external tools, or
// digest scans. Ordinary instances do not depend on the pool being present.
func Current(path string) (string, error) {
	return current(path, false)
}

func current(path string, verify bool) (string, error) {
	dir := filepath.Dir(path)
	if _, err := os.Lstat(filepath.Join(dir, swapName)); !os.IsNotExist(err) {
		return "", recoveryError(errors.New("unfinished data disk swap"))
	}
	expected, err := marker(dir)
	if err != nil {
		return "", broken(err)
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && expected == "" {
		return "", nil
	}
	if err != nil {
		return "", broken(err)
	}
	if !info.Mode().IsRegular() {
		if expected != "" {
			return "", broken(errors.New("missing private layer"))
		}
		return "", nil
	}
	h, err := readHeader(path, false)
	if err != nil {
		if expected != "" {
			return "", broken(err)
		}
		return "", nil // ordinary images use the engine's existing checks
	}
	if expected == "" && !strings.Contains(strings.ToLower(h.base), poolName) {
		return "", nil
	}
	id := ObjectID(h.base)
	if id == "" || expected != "" && expected != id {
		return "", broken(errors.New("invalid object reference"))
	}
	if err = directory(dir); err != nil {
		return "", broken(err)
	}
	if _, err = regular(path); err != nil {
		return "", broken(err)
	}
	obj, err := inspect(filepath.Dir(dir), id)
	if err != nil && !(verify && err == errAttributes) {
		return "", broken(err)
	}
	if obj.Virtual != h.size {
		return "", broken(errors.New("virtual length mismatch"))
	}
	return id, nil
}

// RequirePrivate protects operations whose output must be independent.
func RequirePrivate(i int, path string) error {
	id, err := Current(path)
	if err != nil {
		return err
	}
	if id != "" {
		return disk.DetachFirst(i)
	}
	return nil
}

func save(path string, fn func(io.Writer) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	if err = fn(f); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	err = f.Close()
	return err
}

func flush(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
