package emu

import (
	"context"
	"errors"

	"modavd/internal/avd"
	"modavd/internal/bootcount"
	"modavd/internal/emu/precheck"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
)

// startCountBoot is a variable for tests.
var startCountBoot = bootcount.Go

// countBoot hands the outcome of a start to the monthly boot count. A start that found the instance already running
// booted nothing.
func (m *Manager) countBoot(i int, res *StartResult, err error) {
	// A canceled wait or failed window attachment leaves the guest's boot
	// outcome unknown. In particular, an adoption has no launcher result.
	if errors.Is(err, errGameWindow) || errors.Is(err, context.Canceled) {
		return
	}
	result := bootcount.Result(err)
	if result == "" || (err == nil && (res == nil || !res.Launched)) {
		return
	}
	startCountBoot(func() (bootcount.Boot, bool) {
		in, err := avd.Get(m.Root, i)
		if err != nil {
			return bootcount.Boot{}, false
		}
		b, ok := bootCountOf(in.Engine, m.Root.InstanceMeta(i), result)
		b.Version, b.GPU = m.Root.ReportVersionText(), bootcount.GPUVendor(precheck.CachedGPUVendorID())
		return b, ok
	})
}

// bootCountOf reads what is counted of an instance: its own encryption mode, not what a new one would get.
func bootCountOf(kind engine.Kind, meta *jsonord.Obj, result string) (bootcount.Boot, bool) {
	b := bootcount.Boot{Encrypted: avd.DataEncryptionMeta(meta) != avd.DataEncryptionNone, Result: result}
	switch kind {
	case engine.Classic:
		b.Android = "14"
	case engine.Next:
		b.Android = "17"
	default:
		return b, false
	}
	return b, true
}
