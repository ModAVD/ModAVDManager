//go:build linux && amd64

// Copyright 2026 3265204
// SPDX-License-Identifier: AGPL-3.0-or-later

package linux

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/hostcpu"
)

func cpuFile(dir, name string) string {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// Reject a partial list rather than silently truncating CPUs above the limit.
func cpuList(text string) hostcpu.Set {
	var mask hostcpu.Set
	for span := range strings.SplitSeq(text, ",") {
		lo, hi, interval := strings.Cut(span, "-")
		if !interval {
			hi = lo
		}
		a, err := strconv.Atoi(lo)
		b, err2 := strconv.Atoi(hi)
		if err != nil || err2 != nil || a < 0 || b < a || b >= hostcpu.MaxCPUs || strconv.Itoa(a) != lo || strconv.Itoa(b) != hi {
			return hostcpu.Set{}
		}
		for i := a; i <= b; i++ {
			if mask.Has(i) {
				return hostcpu.Set{}
			}
			mask.Add(i)
		}
	}
	return mask
}

func l3Cache(dir string) hostcpu.Cache {
	var cache hostcpu.Cache
	paths, err := filepath.Glob(filepath.Join(dir, "cache", "index[0-9]*"))
	if err != nil {
		return cache
	}
	for _, path := range paths {
		if cpuFile(path, "level") != "3" || cpuFile(path, "type") != "Unified" {
			continue
		}
		// sysfs cache sizes are expressed in KiB, e.g. 32768K.
		size, ok := strings.CutSuffix(cpuFile(path, "size"), "K")
		kib, err := strconv.ParseUint(size, 10, 22)
		if cache.Size != 0 || !ok || err != nil || kib == 0 {
			return hostcpu.Cache{}
		}
		cache = hostcpu.Cache{Size: uint32(kib << 10), Mask: cpuList(cpuFile(path, "shared_cpu_list"))}
	}
	return cache
}

// CCDTopology requires AMD and complete sysfs data. Cache index numbers and
// kernel cache IDs need not be contiguous or match a user's group numbers.
func CCDTopology() ([]hostcpu.Cache, []hostcpu.Set) {
	info := cpuFile("/proc", "cpuinfo")
	amd := false
	for line := range strings.Lines(info) {
		key, value, _ := strings.Cut(line, ":")
		if strings.TrimSpace(key) == "vendor_id" {
			if strings.TrimSpace(value) != "AuthenticAMD" {
				return nil, nil
			}
			amd = true
		}
	}
	if !amd {
		return nil, nil
	}
	return cacheLayout("/sys/devices/system/cpu")
}

func cacheLayout(base string) ([]hostcpu.Cache, []hostcpu.Set) {
	online := cpuList(cpuFile(base, "online"))
	var caches []hostcpu.Cache
	var cores []hostcpu.Set
	var cacheAt [hostcpu.MaxCPUs]hostcpu.Cache
	var coreAt [hostcpu.MaxCPUs]hostcpu.Set
	for cpu := range online.CPUs {
		dir := filepath.Join(base, "cpu"+strconv.Itoa(cpu))
		c := l3Cache(dir)
		core := cpuList(cpuFile(dir, "topology/thread_siblings_list"))
		if c.Mask.Intersect(online) != c.Mask || core.Intersect(c.Mask) != core || !core.Has(cpu) {
			return nil, nil
		}
		// Every member must give the same answer in both directions.
		if cacheAt[cpu].Mask.Empty() {
			caches = append(caches, c)
		}
		if coreAt[cpu].Empty() {
			cores = append(cores, core)
		}
		for i := range c.Mask.CPUs {
			if !cacheAt[i].Mask.Empty() && cacheAt[i] != c {
				return nil, nil
			}
			cacheAt[i] = c
		}
		for i := range core.CPUs {
			if !coreAt[i].Empty() && coreAt[i] != core {
				return nil, nil
			}
			coreAt[i] = core
		}
	}
	if len(caches) < 2 || cpuList(cpuFile(base, "online")) != online {
		return nil, nil
	}
	return caches, cores
}

// ProcessorTime and KVMThread.CPUTime use USER_HZ ticks. The guest columns
// in /proc/stat are already included in user and nice. Treat iowait as idle.
type ProcessorTime struct{ Total, Idle uint64 }

func LogicalProcessorTimes() []ProcessorTime {
	return processorTimes(cpuFile("/proc", "stat"))
}

func processorTimes(stat string) []ProcessorTime {
	var times []ProcessorTime
	var seen hostcpu.Set
	for line := range strings.Lines(stat) {
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		f := strings.Fields(line)
		if f[0] == "cpu" {
			continue
		}
		id, err := strconv.Atoi(f[0][3:])
		if err != nil || id < 0 || id >= hostcpu.MaxCPUs || len(f) < 9 || seen.Has(id) {
			return nil
		}
		seen.Add(id)
		for len(times) <= id {
			times = append(times, ProcessorTime{})
		}
		for i, raw := range f[1:9] {
			n, err := strconv.ParseUint(raw, 10, 64)
			if err != nil || n > math.MaxUint64-times[id].Total {
				return nil
			}
			times[id].Total += n
			if i == 3 || i == 4 {
				times[id].Idle += n
			}
		}
	}
	return times
}
