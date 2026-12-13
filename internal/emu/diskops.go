package emu

// The data disk tools per engine (ENGINE-DESIGN §7.10): the new engine's first
// version has none of them on. Every entry asks here before it opens a disk
// file or runs qemu-img -- the disk commands (CLI, HTTP and MCP all go through
// the Manager's Disk* methods), the boot's automatic steps (auto grow, auto
// trim, download disk, prefetch), and `set --data-gb`, which avd.Update
// refuses for a new instance.

import (
	"modavd/internal/engine"
	"modavd/internal/errs"
)

// diskOpsFor is the disk capabilities of an engine. An unknown engine gets
// none: it must not touch disks either (ENGINE-DESIGN §2.1).
func diskOpsFor(k engine.Kind) engine.DiskOps {
	spec, _ := engine.For(k)
	return spec.Disk
}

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

// skipDiskStep is the background steps' check: when the engine has no such
// tool it logs one line and reports true, so the step returns without touching
// anything. A boot is never failed for it.
func (m *Manager) skipDiskStep(i int, k engine.Kind, supported bool, what string) bool {
	if supported {
		return false
	}
	m.Log.Infof("%s：已跳过", diskToolRefusal(i, k, what).Error())
	return true
}
