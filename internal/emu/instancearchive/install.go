package instancearchive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// Install stages beside the final AVD (so all backing paths still resolve when moved).
// The existing create lock is held by the caller. Only an owned, complete tree is registered.
func Install(ctx context.Context, dst string, build func(string) error, register func() error) (err error) {
	if _, e := os.Lstat(dst); !errors.Is(e, os.ErrNotExist) {
		if e == nil {
			return os.ErrExist
		}
		return e
	}
	stage, e := os.MkdirTemp(filepath.Dir(dst), ".modavd-import-*")
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, os.RemoveAll(stage)) }()
	if e = build(stage); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = publishDirectory(stage, dst); e != nil {
		return e
	}
	if e = register(); e != nil {
		return errors.Join(e, os.RemoveAll(dst))
	}
	return nil
}
