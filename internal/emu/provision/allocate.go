package provision

import (
	"path/filepath"

	"modavd/internal/avd"
	"modavd/internal/emu/precheck"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// Allocator selects usable instance slots and checks space with the launch checker.
type Allocator struct {
	Root           *root.Root
	Checker        *precheck.Checker
	CreateLockHeld func(int) bool
}

// FreeIndex is the index Create picks when none is given (the manager names its create job after it).
func (m Allocator) FreeIndex() (int, error) {
	insts, err := avd.List(m.Root)
	if err != nil {
		return 0, err
	}
	existing := map[int]bool{}
	for _, in := range insts {
		existing[in.Index] = true
	}
	return m.NextIndex(existing)
}

// FreeIndexesAt returns the n indexes a batch create takes, in order (ModAVD/ModAVD#240), each as FreeIndex picks it: after
// the highest instance, then the gaps before it. errs.Busy when fewer than n are free, saying how many are.
func (m Allocator) FreeIndexesAt(n int, storageDir string) ([]int, error) {
	insts, err := avd.List(m.Root)
	if err != nil {
		return nil, err
	}
	existing := map[int]bool{}
	for _, in := range insts {
		existing[in.Index] = true
	}
	out := make([]int, 0, n)
	for len(out) < n {
		i, err := m.NextIndexAt(existing, storageDir)
		if err != nil {
			if len(out) > 0 && errs.CodeOf(err) == errs.Busy {
				return nil, errs.Newf(errs.Busy, "只有 %d 个可用的实例编号，无法一次新建 %d 台", len(out), n).
					WithAdvice("请减少本次新建的实例数")
			}
			return nil, err
		}
		existing[i] = true
		out = append(out, i)
	}
	return out, nil
}

// CreateSpaceError is nil when the disk holding the instances has the space a boot needs (check's 磁盘 item), else
// errs.PrecheckFailed with that item's reason and advice. A batch create asks before each instance, so a run of new
// instances stops before the disk fills up. Only the default location tolerates an unreadable free space.
func (m Allocator) CreateSpaceError(storageDir string) error {
	var it precheck.CheckItem
	if storageDir != "" {
		dir, err := m.Root.StorageParent(storageDir)
		if err != nil {
			return err
		}
		it = m.Checker.ExternalDiskItem(dir)
	} else {
		it = m.Checker.DiskItemNow()
	}
	if it.OK == nil || *it.OK {
		return nil
	}
	return errs.New(errs.PrecheckFailed, it.Reason).WithAdvice(it.Advice)
}

// NextIndex is the index FreeIndex picks: the first valid one after the highest in existing that has no leftovers and
// whose ports (in the root's plan) are free, else the smallest such gap before it; an errs.InvalidArgument error when
// mas-avd.json's ports are not ones to start with (root.CheckPorts).
func (m Allocator) NextIndex(existing map[int]bool) (int, error) {
	return m.NextIndexAt(existing, "")
}

// NextIndexAt skips occupied names in the chosen parent. A stray higher
// number outside this root must not change which free slot we try first.
func (m Allocator) NextIndexAt(existing map[int]bool, storageDir string) (int, error) {
	var parent string
	if storageDir != "" {
		var err error
		parent, err = m.Root.StorageParent(storageDir)
		if err != nil {
			return 0, err
		}
	}
	if err := m.Root.CheckPorts(); err != nil {
		return 0, err
	}
	// Leftovers of a half-deleted instance (an .ini or a directory without the other) do not count as instances, but
	// avd.Create refuses their index: skip them here instead of failing with "already exists" (Delete clears them).
	for k := 0; k <= root.MaxIndex; k++ {
		if len(FilesOnDisk(m.Root, k)) > 0 || root.ValidIndex(k) && m.CreateLockHeld(k) {
			existing[k] = true
		}
	}
	var busyErr error
	busyPorts := func(ports []int) []int {
		busy, err := host.BusyPorts(ports)
		if err != nil {
			busyErr = err
			return ports
		}
		return busy
	}
	plan := m.Root.Ports()
	for {
		i, err := avd.FreeIndex(plan, existing, busyPorts)
		if err != nil {
			if busyErr != nil {
				return 0, errs.Wrap(errs.Internal, busyErr, "无法检查实例的连接端口是否可用").WithOutput(busyErr.Error())
			}
			return 0, err
		}
		if parent == "" || !fileOrDirExists(filepath.Join(parent, root.AvdName(i)+".avd")) {
			return i, nil
		}
		existing[i] = true
	}
}
