//go:build (!windows && !linux) || !amd64

package hostsched

import "modavd/internal/host"

func hostCCDs() []ccd                              { return nil }
func openWorkers(host.Process, int, bool) []worker { return nil }
func cpuTimes() []cpuTime                          { return nil }
