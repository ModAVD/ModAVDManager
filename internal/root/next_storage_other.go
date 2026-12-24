//go:build !darwin || !cgo

package root

import (
	"errors"
	"os"

	"modavd/internal/errs"
)

func (r *Root) PrepareNextHome() error {
	base, err := os.OpenRoot(r.Dir)
	if err != nil {
		return err
	}
	defer base.Close()
	for _, path := range []string{"runtime", "runtime/next", "runtime/next/tmp", "runtime/next/home", "runtime/next/home/.android"} {
		if err := base.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return errs.Wrap(errs.NotReady, err, "无法创建当前根目录的私有 Android 目录")
		}
		st, err := base.Lstat(path)
		if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 || (path != "runtime" && st.Mode().Perm()&0077 != 0) {
			return errs.New(errs.NotReady, "Android 私有目录不能是链接或与其他用户共享")
		}
	}
	return nil
}
