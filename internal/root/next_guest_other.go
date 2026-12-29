//go:build !linux

package root

// NextGuestDir keeps the guest components next to the Next engine.
func (r *Root) NextGuestDir() string { return r.EngineEmulatorDir() }
