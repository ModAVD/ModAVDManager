// Copyright 2026 3265204
// SPDX-License-Identifier: AGPL-3.0-or-later

package win

import (
	"encoding/binary"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	activeGroupCount  = modkernel32.NewProc("GetActiveProcessorGroupCount")
	threadDescription = modkernel32.NewProc("GetThreadDescription")
	threadOwner       = modkernel32.NewProc("GetProcessIdOfThread")
	threadAffinity    = modkernel32.NewProc("GetThreadGroupAffinity")
	setThreadMask     = modkernel32.NewProc("SetThreadAffinityMask")
	threadTimes       = modkernel32.NewProc("GetThreadTimes")
)

// CCDTopology only reports AMD hosts whose complete topology fits a single
// GROUP_AFFINITY. A primary-group mask alone cannot describe a spanning thread.
func CCDTopology() ([]L3Group, []uint64) {
	if activeGroupCount.Find() != nil || threadDescription.Find() != nil {
		return nil, nil
	}
	if n, _, _ := activeGroupCount.Call(); uint16(n) != 1 {
		return nil, nil
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return nil, nil
	}
	defer key.Close()
	if vendor, _, err := key.GetStringValue("VendorIdentifier"); err != nil || vendor != "AuthenticAMD" {
		return nil, nil
	}
	return ccdTopology(cacheTopology(), processorTopology(relationProcessorCore), windows.GetActiveProcessorCount(0))
}

// Walk both relationships strictly. Unlike the legacy best-effort L3 probe,
// a partial answer must never renumber a user's saved CCD selection.
func ccdTopology(caches, cores []byte, count uint32) ([]L3Group, []uint64) {
	if count < 2 || count > 64 {
		return nil, nil
	}
	var groups []L3Group
	var siblings []uint64
	for _, table := range []struct {
		raw      []byte
		relation uint32
		offset   int
	}{
		{caches, relationCache, 40}, {cores, relationProcessorCore, 32},
	} {
		var seen uint64
		for raw := table.raw; len(raw) > 0; {
			if len(raw) < 8 || binary.LittleEndian.Uint32(raw) != table.relation {
				return nil, nil
			}
			n := int(binary.LittleEndian.Uint32(raw[4:]))
			if n < table.offset+16 || n > len(raw) {
				return nil, nil
			}
			rec := raw[:n]
			raw = raw[n:]
			if table.relation == relationCache && rec[8] != 3 {
				continue
			}
			// CACHE_RELATIONSHIP.GroupCount was reserved (zero) before Server 2022.
			groupsInRecord := binary.LittleEndian.Uint16(rec[table.offset-2:])
			if groupsInRecord > 1 || (table.relation == relationProcessorCore && groupsInRecord != 1) ||
				binary.LittleEndian.Uint16(rec[table.offset+8:]) != 0 {
				return nil, nil
			}
			mask := binary.LittleEndian.Uint64(rec[table.offset:])
			if mask == 0 || seen&mask != 0 {
				return nil, nil
			}
			seen |= mask
			if table.relation == relationCache {
				size := binary.LittleEndian.Uint32(rec[12:])
				if size == 0 || binary.LittleEndian.Uint32(rec[16:]) != 0 {
					return nil, nil
				} // CacheUnified
				groups = append(groups, L3Group{Size: size, Mask: mask})
			} else {
				siblings = append(siblings, mask)
			}
		}
		if seen != (uint64(1)<<count)-1 {
			return nil, nil
		}
	}
	if len(groups) < 2 {
		return nil, nil
	}
	return groups, siblings
}

// WHPXThread keeps an open handle for the entire binding. Reopening a thread by
// ID at restore time could change a different thread after the ID was reused.
type WHPXThread struct {
	h    windows.Handle
	name string
}

func (t WHPXThread) Close() { windows.CloseHandle(t.h) }

func description(h windows.Handle) string {
	var p *uint16
	hr, _, _ := threadDescription.Call(uintptr(h), uintptr(unsafe.Pointer(&p)))
	if int32(hr) < 0 || p == nil {
		return ""
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(p)))
	return windows.UTF16PtrToString(p)
}

// WHPXThreads matches the exact names assigned by QEMU's whpx-accel-ops.c
// and requires the full set described by this running process's -smp.
func WHPXThreads(p Process, count int, write bool) ([]WHPXThread, bool) {
	if p.Created == 0 || count < 1 || count > 64 || threadDescription.Find() != nil {
		return nil, false
	}
	process, err := p.open(syscall.SYNCHRONIZE)
	if err != nil {
		return nil, false
	}
	defer syscall.CloseHandle(process)
	if !running(process) {
		return nil, false
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return nil, false
	}
	defer windows.CloseHandle(snap)
	threads := make([]WHPXThread, count)
	complete := false
	defer func() {
		if !complete {
			for _, t := range threads {
				if t.h != 0 {
					t.Close()
				}
			}
		}
	}()
	access := uint32(windows.THREAD_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE)
	var e windows.ThreadEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	found := 0
	for err = windows.Thread32First(snap, &e); err == nil; err = windows.Thread32Next(snap, &e) {
		e.Size = uint32(unsafe.Sizeof(e))
		if e.OwnerProcessID != p.PID {
			continue
		}
		h, err := windows.OpenThread(access, false, e.ThreadID)
		if err != nil {
			continue
		} // an unrelated short-lived worker may have exited
		owner, _, _ := threadOwner.Call(uintptr(h))
		if uint32(owner) != p.PID {
			windows.CloseHandle(h)
			continue
		}
		name := description(h)
		if !strings.HasPrefix(name, "CPU ") || !strings.HasSuffix(name, "/WHPX") {
			windows.CloseHandle(h)
			continue
		}
		id, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "CPU "), "/WHPX"))
		if err != nil || id < 0 || id >= count || name != "CPU "+strconv.Itoa(id)+"/WHPX" || threads[id].h != 0 {
			windows.CloseHandle(h)
			return nil, false
		}
		if write {
			// Ask for set access only on verified workers. Keep the first
			// handle until the second open so the object cannot be reused.
			rw, err := windows.OpenThread(access|windows.THREAD_SET_INFORMATION, false, e.ThreadID)
			windows.CloseHandle(h)
			if err != nil {
				return nil, false
			}
			h = rw
			owner, _, _ = threadOwner.Call(uintptr(h))
			if uint32(owner) != p.PID || description(h) != name {
				windows.CloseHandle(h)
				return nil, false
			}
		}
		threads[id] = WHPXThread{h, name}
		found++
	}
	if err != windows.ERROR_NO_MORE_FILES || found != count || !running(process) {
		return nil, false
	}
	complete = true
	return threads, true
}

// Mask returns zero for a retired, renamed or inaccessible worker.
func (t WHPXThread) Mask() uint64 {
	var a struct {
		Mask     uintptr
		Group    uint16
		Reserved [3]uint16
	}
	if state, err := windows.WaitForSingleObject(t.h, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) || description(t.h) != t.name {
		return 0
	}
	ok, _, _ := threadAffinity.Call(uintptr(t.h), uintptr(unsafe.Pointer(&a)))
	if ok == 0 || a.Group != 0 {
		return 0
	}
	return uint64(a.Mask)
}

// Swap returns the previous mask, or zero on failure.
func (t WHPXThread) Swap(mask uint64) uint64 {
	old, _, _ := setThreadMask.Call(uintptr(t.h), uintptr(mask))
	return uint64(old)
}

func (t WHPXThread) CPUTime() (uint64, bool) {
	var created, exit, kernel, user uint64
	ok, _, _ := threadTimes.Call(uintptr(t.h), uintptr(unsafe.Pointer(&created)), uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	return kernel + user, ok != 0
}
