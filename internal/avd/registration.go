package avd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/root"
)

// MovedRoot returns the former root only for a standard registration whose
// instance is gone. A live instance in another folder can be a separate copy.
func MovedRoot(r *root.Root, i int, reg *Ini) string {
	old := filepath.Clean(reg.Value("path"))
	current := Dir(r, i)
	if current != r.DefaultInstanceDir(i) {
		return ""
	}
	rel := filepath.Join(root.AvdDir, root.AvdName(i)+".avd")
	if !filepath.IsAbs(old) || ManagedPathEqual(old, current) ||
		!ManagedPathEqual(reg.Value("path.rel"), rel) ||
		!ManagedPathEqual(filepath.Join(filepath.Base(filepath.Dir(old)), filepath.Base(old)), rel) {
		return ""
	}
	if _, err := os.Lstat(old); !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return filepath.Dir(filepath.Dir(old))
}

// ManagedPathEqual compares registration and disk paths using the host's
// naming rules. A different spelling may still resolve to the same file.
func ManagedPathEqual(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if root.CurrentPlatform().Windows() {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// RepairMovedRegistration is called only before launching an offline instance.
// Leave the config, disk data and other registration values alone.
func RepairMovedRegistration(r *root.Root, i int) (bool, error) {
	p := IniPath(r, i)
	dir, err := r.ResolveInstanceDir(i)
	if err != nil {
		return false, err
	}
	reg, err := ReadIni(p)
	if dir != r.DefaultInstanceDir(i) && err == nil && (!ManagedPathEqual(reg.Value("path"), dir) || reg.Value("path.rel") != "") {
		return false, errs.Newf(errs.PrecheckFailed, "实例 %d 的登记路径与存放目录不符", i)
	}
	if err != nil || ManagedPathEqual(reg.Value("path"), Dir(r, i)) {
		return false, err
	}

	lock, err := r.LockInstanceConfig(i)
	if err != nil {
		return false, err
	}
	defer lock.Unlock()
	reg, err = ReadIni(p)
	if err != nil || ManagedPathEqual(reg.Value("path"), Dir(r, i)) {
		return false, err
	}
	if MovedRoot(r, i, reg) == "" {
		// A copied INI must never make the launcher open the original AVD.
		old := reg.Value("path")
		if filepath.IsAbs(old) {
			a, e1 := os.Stat(old)
			b, e2 := os.Stat(Dir(r, i))
			if e1 == nil && e2 == nil && os.SameFile(a, b) {
				return false, nil
			}
			return false, errs.Newf(errs.PrecheckFailed, "实例 %d 的登记路径指向其他目录，请核对 %s 中的 path", i, p)
		}
		return false, nil
	}
	for _, dir := range []string{r.AvdHome(), Dir(r, i)} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return false, fmt.Errorf("not an instance directory: %s", dir)
		}
	}
	for _, file := range []string{p, ConfigPath(r, i)} {
		if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() {
			return false, fmt.Errorf("not a regular instance file: %s", file)
		}
	}
	reg.Set("path", Dir(r, i))
	reg.Set("path.rel", filepath.Join(root.AvdDir, root.AvdName(i)+".avd"))
	if err := WriteIni(p, reg); err != nil {
		return false, err
	}
	return true, nil
}
