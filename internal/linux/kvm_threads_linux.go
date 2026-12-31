//go:build linux && amd64

// Copyright 2026 3265204
// SPDX-License-Identifier: AGPL-3.0-or-later

package linux

import (
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"modavd/internal/hostcpu"
)

// A duplicated descriptor is still just one vCPU. No inference from the
// number, name or CPU load of QEMU's renderer and I/O threads.
func kvmCount(dir string) int {
	fds, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	ids := make(map[int]bool)
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(dir, fd.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return 0
		}
		s, ok := strings.CutPrefix(target, "anon_inode:kvm-vcpu:")
		if !ok {
			continue
		}
		id, err := strconv.Atoi(s)
		if err != nil || id < 0 || strconv.Itoa(id) != s {
			return 0
		}
		ids[id] = true
	}
	return len(ids)
}

type taskStat struct {
	name                string
	start, guest, ticks uint64
}

// /proc/PID/task/TID/stat field 43 counts guest time even on builds where
// all threads have the same name. The parenthesized comm may contain ')'.
func readTask(f *os.File, tid int) (taskStat, bool) {
	var data [4096]byte
	n, err := f.ReadAt(data[:], 0)
	if err != io.EOF || n == 0 {
		return taskStat{}, false
	}
	id, rest, ok := strings.Cut(string(data[:n]), " (")
	end := strings.LastIndexByte(rest, ')')
	if !ok || id != strconv.Itoa(tid) || end < 0 {
		return taskStat{}, false
	}
	fields := strings.Fields(rest[end+1:])
	if len(fields) < 41 || fields[0] == "Z" || fields[0] == "X" || fields[0] == "x" {
		return taskStat{}, false
	}
	user, e1 := strconv.ParseUint(fields[11], 10, 64)
	system, e2 := strconv.ParseUint(fields[12], 10, 64)
	start, e3 := strconv.ParseUint(fields[19], 10, 64)
	guest, e4 := strconv.ParseUint(fields[40], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || start == 0 || system > math.MaxUint64-user {
		return taskStat{}, false
	}
	return taskStat{rest[:end], start, guest, user + system}, true
}

// KVMThread keeps the original procfs file open. Once this task exits,
// rereading the file fails even if a new task has already reused its TID.
type KVMThread struct {
	tid      int
	stat     *os.File
	first    taskStat
	writable bool
}

func (t *KVMThread) Close() { t.stat.Close() }

func (t *KVMThread) CPUTime() (uint64, bool) {
	s, ok := readTask(t.stat, t.tid)
	return s.ticks, ok && s.start == t.first.start && s.name == t.first.name &&
		s.guest >= t.first.guest && t.first.guest > 0 && s.ticks >= t.first.ticks
}

func (t *KVMThread) Mask() hostcpu.Set {
	var cpus unix.CPUSet
	if unix.SchedGetaffinity(t.tid, &cpus) != nil {
		return hostcpu.Set{}
	}
	if _, ok := t.CPUTime(); !ok {
		return hostcpu.Set{}
	}
	var out hostcpu.Set
	for i, word := range cpus {
		out[i] = uint64(word)
	}
	return out
}

// Linux has no atomic exchange for affinity. Check the original task and
// expected mask immediately before the syscall. The caller verifies the result.
func (t *KVMThread) Swap(from, to hostcpu.Set) hostcpu.Set {
	if !t.writable || from.Empty() || to.Empty() {
		return hostcpu.Set{}
	}
	var cpus unix.CPUSet
	for cpu := range to.CPUs {
		cpus.Set(cpu)
	}
	if t.Mask() != from || unix.SchedSetaffinity(t.tid, &cpus) != nil {
		return hostcpu.Set{}
	}
	return from
}

// KVMThreads returns only a complete, live set for this process incarnation.
// The main thread must never be selected, even on an unusual QEMU build.
func KVMThreads(p Process, count int, write bool) []*KVMThread {
	if _, err := p.checkedStat(); err != nil || count < 1 || count > 64 {
		return nil
	}
	threads := guestThreads(procFile(p.PID, ""), int(p.PID), count, write)
	if _, err := p.checkedStat(); err != nil {
		for _, t := range threads {
			t.Close()
		}
		return nil
	}
	return threads
}

func guestThreads(dir string, pid, count int, write bool) (result []*KVMThread) {
	tasks := filepath.Join(dir, "task")
	fds := filepath.Join(dir, "fd")
	if kvmCount(fds) != count {
		return nil
	}
	entries, err := os.ReadDir(tasks)
	if err != nil {
		return nil
	}
	var found []*KVMThread
	defer func() {
		if result == nil {
			for _, t := range found {
				t.Close()
			}
		}
	}()
	for _, entry := range entries {
		tid, err := strconv.Atoi(entry.Name())
		if err != nil || tid <= 1 || !entry.IsDir() {
			return nil
		}
		f, err := os.Open(filepath.Join(tasks, entry.Name(), "stat"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil
		}
		s, ok := readTask(f, tid)
		if !ok || s.guest == 0 {
			f.Close()
			if !ok {
				return nil
			}
			continue
		}
		found = append(found, &KVMThread{tid, f, s, write})
		if tid == pid || len(found) > count {
			return nil
		}
	}
	if len(found) != count || kvmCount(fds) != count {
		return nil
	}
	return found
}
