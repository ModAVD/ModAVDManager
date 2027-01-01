package sharedisk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func (v Volume) verifyContents(ctx context.Context, obj object) error {
	if err := v.check(ctx, obj.path(objectImage)); err != nil {
		return err
	}
	if obj.Seed != "" {
		path := obj.path(obj.Seed)
		format, err := localFormat(path)
		if err != nil {
			return err
		}
		if format == "qcow2" {
			if err = v.check(ctx, path); err != nil {
				return err
			}
		}
	}
	if _, err := obj.match(ctx, nil); err != nil {
		return err
	}
	content, err := v.scanObject(ctx, obj)
	if err != nil {
		return err
	}
	if content.id != obj.checksum() {
		return broken(errors.New("shared data checksum mismatch"))
	}
	return ctx.Err()
}

// Pin the original files across the scan. An archive program may replace a
// file or preserve its length and mtime even when writing different bytes.
type restoredFile struct {
	file   *os.File
	before os.FileInfo
	change string
	seal   bool
}

func pinRestored(path string, image bool) (restoredFile, error) {
	st, err := regular(path)
	if err != nil {
		return restoredFile{}, err
	}
	seal := image && st.Mode().Perm()&0222 != 0
	f, err := openRestored(path, seal)
	if err != nil {
		return restoredFile{}, err
	}
	before, err := f.Stat()
	if err == nil && (!os.SameFile(before, st) || before.Mode() != st.Mode()) {
		err = errors.New("restored file changed before verification")
	}
	if err != nil {
		f.Close()
		return restoredFile{}, err
	}
	return restoredFile{f, before, restoreChange(f), seal}, nil
}

func (f restoredFile) check() error {
	if err := unchanged(f.file.Name(), f.before); err != nil {
		return err
	}
	if f.change == "" || restoreChange(f.file) != f.change {
		return fmt.Errorf("file changed during verification: %s", f.file.Name())
	}
	return nil
}

// Only explicit verification can repair attributes. The pool lock excludes
// other manager writers. Never bless a new baseline or seal writable files
// before the original index and the logical disk have both been verified.
func (p *Plan) verifyRestored(ctx context.Context, obj object) error {
	if obj.checksum() == "" {
		return broken(errNoBaseline)
	}
	names := []string{objectMeta, objectIndex, objectImage}
	if obj.Seed != "" {
		names = append(names, obj.Seed)
	}
	// A backup may include an empty index directory left after both
	// renames. Leave cleanup to the next sweep, and recheck after hashing.
	if _, err := obj.indexStages(); err != nil {
		return err
	}
	files := make(map[string]restoredFile, len(names))
	for _, name := range names {
		f, err := pinRestored(obj.path(name), name == objectImage || name == obj.Seed)
		if err != nil {
			return err
		}
		defer f.file.Close()
		files[name] = f
	}
	if err := p.verifyContents(ctx, obj); err != nil {
		return err
	}

	// Stage outside the object so a crash leaves the original checks in
	// effect and a recognizable, disposable build directory.
	updated := obj
	updated.Modified = files[objectImage].before.ModTime().UnixNano()
	if obj.Seed != "" {
		updated.SeedModified = files[obj.Seed].before.ModTime().UnixNano()
	}
	var meta string
	if updated != obj {
		dir, err := os.MkdirTemp(filepath.Dir(obj.dir), ".build-")
		if err != nil {
			return err
		}
		defer os.Remove(dir)
		meta = filepath.Join(dir, objectMeta)
		defer os.Remove(meta)
		if err = save(meta, func(w io.Writer) error { return json.NewEncoder(w).Encode(updated) }); err != nil {
			return err
		}
	}
	if err := p.stable(); err != nil {
		return err
	}
	if id, err := current(p.Overlay, true); err != nil || id != obj.ID {
		return errors.New("shared disk reference changed during verification")
	}
	if fresh, err := inspect(p.parent(), obj.ID); err != errAttributes || fresh != obj {
		return errors.New("shared disk changed during verification")
	}
	if _, err := obj.indexStages(); err != nil {
		return err
	}
	for _, f := range files {
		if err := f.check(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, f := range files {
		if !f.seal {
			continue
		}
		if err := f.check(); err != nil {
			return err
		}
		if err := f.file.Chmod(0400); err != nil {
			return err
		}
		if err := f.file.Sync(); err != nil {
			return err
		}
	}
	for _, f := range files {
		if err := unchanged(f.file.Name(), f.before); err != nil {
			return err
		}
	}
	if meta == "" {
		return nil
	}
	// Release the old manifest before its write-through replacement on Windows.
	if err := files[objectMeta].file.Close(); err != nil {
		return err
	}
	return publishIndex(meta, obj.path(objectMeta))
}
