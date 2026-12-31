//go:build windows && amd64

package hostsched

import (
	"sync"

	"modavd/internal/host"
	"modavd/internal/hostcpu"
)

var hostCCDs = sync.OnceValue(func() []ccd {
	caches, cores := host.CCDTopology()
	var l3 []hostcpu.Cache
	var siblings []cpuSet
	for _, g := range caches {
		l3 = append(l3, hostcpu.Cache{Size: g.Size, Mask: cpuSet{g.Mask}})
	}
	for _, core := range cores {
		siblings = append(siblings, cpuSet{core})
	}
	return topology(l3, siblings)
})

type whpxWorker struct{ host.WHPXThread }

func (t whpxWorker) Mask() cpuSet { return cpuSet{t.WHPXThread.Mask()} }
func (t whpxWorker) Swap(_, to cpuSet) cpuSet {
	if to != (cpuSet{to[0]}) || to[0] == 0 {
		return cpuSet{}
	}
	return cpuSet{t.WHPXThread.Swap(to[0])}
}

func openWorkers(p host.Process, count int, write bool) []worker {
	threads, ok := host.WHPXThreads(p, count, write)
	if !ok {
		return nil
	}
	out := make([]worker, len(threads))
	for i, t := range threads {
		out[i] = whpxWorker{t}
	}
	return out
}

func cpuTimes() []cpuTime {
	times, ok := host.LogicalProcessorTimes()
	if !ok {
		return nil
	}
	out := make([]cpuTime, len(times))
	for i, t := range times {
		out[i] = cpuTime{total: t.Kernel + t.User, idle: t.Idle}
	}
	return out
}
