//go:build linux && amd64

package hostsched

import (
	"sync"

	"modavd/internal/host"
)

var hostCCDs = sync.OnceValue(func() []ccd { return topology(host.CCDTopology()) })

func openWorkers(p host.Process, count int, write bool) []worker {
	threads := host.KVMThreads(p, count, write)
	out := make([]worker, len(threads))
	for i, t := range threads {
		out[i] = t
	}
	return out
}

func cpuTimes() []cpuTime {
	times := host.LogicalProcessorTimes()
	out := make([]cpuTime, len(times))
	for i, t := range times {
		out[i] = cpuTime{total: t.Total, idle: t.Idle}
	}
	return out
}
