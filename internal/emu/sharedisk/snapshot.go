package sharedisk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

// Forks already know which bytes to share. A random, stable object handle
// identifies this particular snapshot even before its content index exists.
// It is NEVER used as evidence of equality between unrelated disks.
//
// Keep the existing relative backing and make a private, read-only copy of
// that (normally small or sparse) seed. No part of the large overlay is
// read or written here. Link it only in Commit, after the copy is ready.
func (p *Plan) snapshot(ctx context.Context, h imageHeader, x *index) (bool, error) {
	if p.CopyBase == nil || h.base != filepath.Base(p.Local) || !validSeed(h.base) {
		return false, nil
	}
	parent, err := p.ensurePool()
	if err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp(parent, ".build-")
	if err != nil {
		return false, err
	}
	defer func() {
		if p.pending == nil {
			discard(tmp)
		}
	}()
	// Test the file system with a scratch file, not the user's disk.
	probe := filepath.Join(tmp, objectMeta)
	if err = save(probe, func(io.Writer) error { return nil }); err != nil {
		return false, err
	}
	link := filepath.Join(tmp, objectImage)
	if err = stageSource(probe, link); err != nil {
		return false, nil
	}
	if err = os.Remove(link); err != nil {
		return false, err
	}
	if err = os.Remove(probe); err != nil {
		return false, err
	}

	n, err := allocated(p.Local)
	if err != nil {
		return false, err
	}
	if err = p.space(n); err != nil {
		return false, err
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		return false, err
	}
	id := hex.EncodeToString(key[:])
	if x != nil {
		// A merge already scanned this disk. Publish the known content
		// address without converting unchanged gigabytes to another image.
		id = x.id
		if err = save(filepath.Join(tmp, objectIndex), func(w io.Writer) error { return x.write(ctx, w) }); err != nil {
			return false, err
		}
	}
	seed := filepath.Join(tmp, h.base)
	p.report("store", 0, 1)
	if err = p.CopyBase(ctx, p.Local, seed); err != nil {
		return false, err
	}
	if err = sealFile(seed); err != nil {
		return false, err
	}
	st, err := regular(seed)
	if err != nil {
		return false, err
	}
	if st.Size() != p.base.Size() {
		return false, errors.New("incomplete seed copy")
	}
	obj := object{ID: id, Virtual: h.size, Length: p.before.Size(), Modified: p.before.ModTime().UnixNano(),
		Seed: h.base, SeedLength: st.Size(), SeedModified: st.ModTime().UnixNano(), dir: tmp}
	if x != nil {
		obj.Content, obj.Blocks = x.id, x.count
	}
	if err = save(probe, func(w io.Writer) error { return json.NewEncoder(w).Encode(obj) }); err != nil {
		return false, err
	}
	if err = syncDir(tmp); err != nil {
		return false, err
	}
	// Keep the seed outside the object namespace until Commit. A crash
	// while copying the sibling cannot leave a broken indexed object.
	p.pending = &obj
	p.Result.NewObject = true
	p.Result.Object = id
	p.Result.ImageBytes = p.Result.BeforeBytes
	seedBytes, err := allocated(obj.path(h.base))
	if err != nil {
		return false, err
	}
	p.Result.ImageBytes += seedBytes
	p.Result.IndexBytes, err = allocated(obj.path(objectMeta))
	if err != nil {
		return false, err
	}
	if x != nil {
		n, err := allocated(obj.path(objectIndex))
		if err != nil {
			return false, err
		}
		p.Result.IndexBytes += n
		p.Result.Content, p.Result.IndexCreated = x.id, true
	}
	return true, p.stageLayer(ctx, backing(id), "qcow2", h.size, true)
}

// The new layer is empty. Its backing will be the original file itself, not
// a file claimed to be equivalent by a hash. -u only defers opening that
// backing until the atomic handover. The chain is checked before replacement.
func (p *Plan) emptyLayer(ctx context.Context, path, rel string, size int64) error {
	if _, err := p.command(ctx, "create", "-q", "-u", "-f", "qcow2", "-F", "qcow2", "-b", rel, path, strconv.FormatInt(size, 10)); err != nil {
		return err
	}
	if err := flush(path); err != nil {
		return err
	}
	return confirmLayer(path, rel, size)
}

func confirmLayer(path, rel string, size int64) error {
	if _, err := regular(path); err != nil {
		return err
	}
	h, err := header(path)
	if err != nil {
		return err
	}
	if h.size != size || h.base != rel {
		return errors.New("unexpected shared layer")
	}
	return nil
}

// Link and replace run under both lifecycle and pool locks. The only
// temporary second name belongs to a pending object that inspect refuses.
// Never chmod the old source through a hard link. On success, after the
// atomic swap leaves a single name, seal it before releasing either lock.
func (p *Plan) stageImage() error {
	obj := p.pending
	dst := obj.path(objectImage)
	if err := stageSource(p.Overlay, dst); err != nil {
		return err
	}
	st, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	if !transferred(p.before, st) || st.Size() != obj.Length || st.ModTime().UnixNano() != obj.Modified {
		return errors.New("source changed before transfer")
	}
	p.acquired = st
	return nil
}

func (p *Plan) linkSource(ctx context.Context) error {
	obj := p.pending
	if p.acquired == nil {
		if err := p.stageImage(); err != nil {
			return err
		}
	}
	if err := syncDir(obj.dir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	final := filepath.Join(p.parent(), poolName, obj.ID)
	if _, err := os.Lstat(final); !os.IsNotExist(err) {
		return errors.New("object already exists")
	}
	if err := publish(obj.dir, final); err != nil {
		// Rename can succeed before a directory sync reports an error.
		// Only clean up the object we actually staged.
		if fi, e := os.Lstat(filepath.Join(final, objectImage)); e == nil && os.SameFile(fi, p.acquired) {
			obj.dir = final
		}
		return err
	}
	obj.dir = final
	if err := p.check(ctx, p.stage); err != nil {
		return err
	}
	info, err := p.info(ctx, p.stage, imageHeader{size: obj.Virtual, base: backing(obj.ID)})
	if err != nil {
		return err
	}
	if info.BackingFilenameFmt != "qcow2" {
		return errors.New("invalid shared layer format")
	}
	if err = unchanged(p.stage, p.ready); err != nil {
		return err
	}
	if err = unchanged(p.Local, p.base); err != nil {
		return err
	}
	return ctx.Err()
}

func (p *Plan) dropPending() {
	path := p.pending.path(objectImage)
	if st, err := os.Lstat(path); err == nil {
		current, err := os.Lstat(p.Overlay)
		if err != nil || !os.SameFile(p.before, current) || !transferred(current, st) {
			return
		} // possibly committed
		if os.Remove(path) != nil {
			return
		}
	} else if !os.IsNotExist(err) {
		return
	}
	discard(p.pending.dir)
}

// Keep the writable handle until after the attribute change, so Windows
// can flush the file and its read-only attribute before we clear the record.
func sealImage(obj object, expected fileStamp) error {
	path := obj.path(objectImage)
	st, err := regular(path)
	if err != nil {
		return err
	}
	if expected.Number == 0 || stamp(path, st) != expected {
		return errors.New("wrong snapshot file")
	}
	if err = sealFile(path); err != nil {
		return err
	}
	if err = syncDir(obj.dir); err != nil {
		return err
	}
	_, err = inspect(filepath.Dir(filepath.Dir(obj.dir)), obj.ID)
	return err
}

func validSeed(name string) bool { return name == "userdata.img" || name == "userdata-qemu.img" }

// Open for writing before setting read-only. Windows needs the writable
// handle to flush attributes. Recovery can encounter an already sealed file.
func sealFile(path string) error {
	st, err := regular(path)
	if err != nil {
		return err
	}
	if st.Mode().Perm()&0222 == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	now, err := f.Stat()
	if err == nil && !os.SameFile(now, st) {
		err = errors.New("snapshot file changed")
	}
	if err == nil {
		err = f.Chmod(0400)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
