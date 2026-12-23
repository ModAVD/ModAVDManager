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
	stage := stageFor(dst)
	if e := os.Mkdir(stage, 0700); e != nil {
		return e
	}
	published := false
	defer func() {
		if !published {
			err = errors.Join(err, os.RemoveAll(stage))
		}
	}()
	if e := os.WriteFile(filepath.Join(stage, stageMarker), []byte(filepath.Base(dst)), 0600); e != nil {
		return e
	}
	var e error
	if e = build(stage); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = publishDirectory(stage, dst); e != nil {
		return e
	}
	published = true
	if e = os.Remove(filepath.Join(dst, stageMarker)); e != nil {
		return errors.Join(e, os.RemoveAll(dst))
	}
	if e = register(); e != nil {
		return errors.Join(e, os.RemoveAll(dst))
	}
	return nil
}
