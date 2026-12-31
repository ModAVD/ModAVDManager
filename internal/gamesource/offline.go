// SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"modavd/internal/errs"
)

// OfflinePaths discovers disks only for a stopped vendor instance. The caller
// must still open both for stable reading before using either one. An empty
// sdcard means that shared storage is on the data disk itself. Call release
// after both disks close.
func OfflinePaths(ctx context.Context, s Source) (data, sdcard string, release func(), err error) {
	if !s.Valid() {
		return "", "", nil, errs.New(errs.InvalidArgument, "请选择源模拟器和实例")
	}
	i, err := locate(s)
	if err != nil {
		return "", "", nil, err
	}
	data, sdcard, err = i.offlinePaths(ctx, s)
	if err != nil {
		return "", "", nil, err
	}
	_, release, err = reservePlayer(playerKey(i, s), true, s.BrowseID)
	return data, sdcard, release, err
}

func (i installation) offlinePaths(ctx context.Context, s Source) (data, sdcard string, err error) {
	p, err := i.player(ctx, s)
	if err != nil {
		return "", "", err
	}
	if p.Running || p.Ready || p.enginePID != 0 || p.unknownState {
		return "", "", errors.ErrUnsupported
	}
	layouts, err := i.keymapLayouts()
	if err != nil {
		return "", "", err
	}
	for _, layout := range layouts {
		dir := filepath.Join(layout.data, layout.prefix+strconv.Itoa(s.Index))
		vm, e := openKeymapRoot(dir)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return "", "", e
		}
		defer vm.Close()
		if data != "" {
			return "", "", errors.ErrUnsupported
		}
		for _, ext := range []string{".vdi", ".vmdk"} {
			image := "data" + ext
			if _, e := vm.Lstat(image); errors.Is(e, os.ErrNotExist) {
				continue
			}
			if data != "" || !diskFile(vm, image) {
				return "", "", errors.ErrUnsupported
			}
			data = filepath.Join(dir, image)
			if i.kind == "ldplayer" {
				card := "sdcard" + ext
				if !diskFile(vm, card) {
					return "", "", errors.ErrUnsupported
				}
				sdcard = filepath.Join(dir, card)
			}
		}
		if data == "" {
			return "", "", errors.ErrUnsupported
		}
	}
	if data == "" {
		return "", "", os.ErrNotExist
	}
	return data, sdcard, nil
}

func diskFile(vm *os.Root, name string) bool {
	st, err := vm.Lstat(name)
	return err == nil && st.Mode().IsRegular() && !keymapIsLink(st)
}
