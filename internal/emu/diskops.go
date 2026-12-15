package emu

// The data disk tools per engine (ENGINE-DESIGN §7.10): the new engine's first
// version supports only prefetch. Every entry asks here before it opens a disk
// file or runs qemu-img -- the disk commands (CLI, HTTP and MCP all go through
// the Manager's Disk* methods), the boot's automatic steps (auto grow, auto
// trim, download disk, prefetch), and `set --data-gb`, which avd.Update
// refuses for a new instance.

import (
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
)

// diskToolRefusal is the error of a disk operation engine k of instance i
// does not support. Build it before any file is touched; what names the
// operation ("整理磁盘").
func diskToolRefusal(i int, k engine.Kind, what string) error {
	if k != engine.Classic && k != engine.Next {
		return errs.Newf(errs.Unsupported, "实例 %d 的引擎 %q 这一版不认识，不能%s", i, k, what)
	}
	return errs.Newf(errs.Unsupported, "新引擎第一版不支持%s", what).
		WithAdvice("以后会按新引擎的磁盘格式开放；现在要改数据盘大小就删掉实例重建")
}

// skipDiskStep is the background steps' check: when the instance's engine has
// no such tool it logs one line and reports true, so the step returns without
// touching anything. An unknown or unclear engine has no tool either:
// strictEngine refuses it and the step is skipped, never run as classic. A boot
// is never failed for it.
func (m *Manager) skipDiskStep(in *avd.Instance, op func(engine.DiskOps) bool, what string) bool {
	spec, err := strictEngine(in)
	if err != nil {
		m.Log.Infof("%s：已跳过（%v）", what, err)
		return true
	}
	if op(spec.Disk) {
		return false
	}
	m.Log.Infof("%s：已跳过", diskToolRefusal(in.Index, spec.Kind, what).Error())
	return true
}
