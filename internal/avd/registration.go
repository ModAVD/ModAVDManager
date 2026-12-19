package avd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/root"
)

// RegistrationMoved reports a managed registration whose old instance directory no longer
// exists. An existing old directory or a custom registration is not evidence of a root move.
func RegistrationMoved(r *root.Root, i int, reg *Ini) bool {
	old := filepath.Clean(reg.Value("path"))
	current := Dir(r, i)
	rel := filepath.Join(root.AvdDir, root.AvdName(i)+".avd")
	if !filepath.IsAbs(old) || registrationPathEqual(old, current) ||
		!registrationPathEqual(reg.Value("path.rel"), rel) ||
		!registrationPathEqual(filepath.Join(filepath.Base(filepath.Dir(old)), filepath.Base(old)), rel) {
		return false
	}
	_, err := os.Lstat(old)
	return errors.Is(err, os.ErrNotExist)
}

func registrationPathEqual(a, b string) bool {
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
	reg, err := ReadIni(p)
	if err != nil || !RegistrationMoved(r, i, reg) {
		return false, err
	}

	lock, err := r.LockInstanceConfig(i)
	if err != nil {
		return false, err
	}
	defer lock.Unlock()
	reg, err = ReadIni(p)
	if err != nil || !RegistrationMoved(r, i, reg) {
		return false, err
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
