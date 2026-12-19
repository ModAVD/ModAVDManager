package emu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/engine"
	"modavd/internal/errs"
)

// The Next launcher may replace a shared overlay whose recorded base disappeared.
// Stop before startup can change instance files. Moving its INI alone is not a disk migration.
func (m *Manager) checkBootSharedOverlays(ctx context.Context, in *avd.Instance, spec engine.Spec) error {
	imageDir := filepath.Join(m.Root.RuntimeSDK(), filepath.Clean(in.Config.Value("image.sysdir.1")))
	for _, overlay := range spec.SharedOverlays {
		if !overlay.CheckBacking {
			continue
		}
		path := filepath.Join(in.Dir, overlay.Name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			if !emuboot.Initialized(m.Root, in.Index) {
				continue // first boot: the engine has not created this overlay yet
			}
			base := filepath.Join(imageDir, strings.TrimSuffix(overlay.Name, ".qcow2"))
			if _, baseErr := os.Stat(base); errors.Is(baseErr, os.ErrNotExist) {
				continue // this system image does not attach a shared disk of this kind
			}
		}
		if err == nil {
			if !info.Mode().IsRegular() {
				err = fmt.Errorf("not a regular instance file: %s", path)
			} else {
				err = m.cloneFiles().CheckSharedBacking(ctx, path, imageDir)
			}
		}
		if err != nil {
			return errs.Wrap(errs.PrecheckFailed, err, fmt.Sprintf("实例 %d 的磁盘后备路径无法确认，已停止开机以保留原文件：%v", in.Index, err)).
				WithAdvice("如果刚移动或重命名整包，且原实例文件尚未改动，请关掉管理器，把原文件夹移回旧位置或改回原名。不要删除实例磁盘")
		}
	}
	return nil
}
