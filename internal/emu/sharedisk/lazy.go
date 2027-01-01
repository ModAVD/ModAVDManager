package sharedisk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// The hash covers the logical guest disk, even when some data comes from
// the snapshot's own immutable seed. It never includes another VM's writes.
func (v Volume) scanObject(ctx context.Context, o object) (*index, error) {
	paths := []string{o.path(objectImage)}
	if o.Seed != "" {
		paths = append(paths, o.path(o.Seed))
	}
	return v.buildIndex(ctx, o.Virtual, paths...)
}

func (o object) checksum() string {
	if o.Seed == "" {
		return o.ID
	}
	return o.Content
}

// ensureIndex is called only while the pool is locked, on explicit indexing,
// verification or an attempt to merge an unrelated existing disk. Publishing
// metadata last makes interrupted builds safe to retry. Cloning and booting
// never scan the contents of a sealed snapshot.
func (v Volume) ensureIndex(ctx context.Context, o object) (object, error) {
	if o.checksum() != "" {
		return o, nil
	}
	if err := v.check(ctx, o.path(objectImage)); err != nil {
		return o, err
	}
	x, err := v.scanObject(ctx, o)
	if err != nil {
		return o, err
	}
	fresh, err := inspect(v.parent(), o.ID)
	if err != nil {
		return o, err
	}
	if fresh != o {
		return o, errors.New("object changed during indexing")
	}
	dir, err := os.MkdirTemp(o.dir, ".index-")
	if err != nil {
		return o, err
	}
	defer discard(dir)
	idx, meta := filepath.Join(dir, objectIndex), filepath.Join(dir, objectMeta)
	if err = save(idx, func(w io.Writer) error { return x.write(ctx, w) }); err != nil {
		return o, err
	}
	o.Content, o.Blocks = x.id, x.count
	if err = save(meta, func(w io.Writer) error { return json.NewEncoder(w).Encode(o) }); err != nil {
		return o, err
	}
	if err = ctx.Err(); err != nil {
		return o, err
	}
	if err = publishIndex(idx, o.path(objectIndex)); err != nil {
		return o, err
	}
	if err = publishIndex(meta, o.path(objectMeta)); err != nil {
		return o, err
	}
	return inspect(v.parent(), o.ID)
}
