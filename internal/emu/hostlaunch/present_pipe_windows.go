//go:build windows

package hostlaunch

import (
	"bytes"
	"debug/pe"
	"os"
	"strconv"
	"syscall"
	"unsafe"

	"modavd/internal/host"
)

// Only a matching compiled host protocol is eligible. The marker selects the
// internal transport ABI, not user authorization; the actual capability is
// the private pipe inherited into this particular pair of launched processes.
func hasPresentPipeProtocol(exe string) bool {
	f, err := pe.Open(exe)
	if err != nil { return false }
	defer f.Close()
	sec := f.Section(".mdpr")
	if sec == nil || sec.Size > 4096 { return false }
	b, err := sec.Data()
	return err == nil && len(b) >= 8 && bytes.Equal(b[:8], []byte("MAVDPR1\x00"))
}

type PresentPipePair struct {
	engineRead, engineWrite syscall.Handle
	windowRead, windowWrite syscall.Handle
}

func NewPresentPipePair(launcher, window string) *PresentPipePair {
	if !hasPresentPipeProtocol(launcher) || !hasPresentPipeProtocol(window) { return nil }
	p := &PresentPipePair{}
	sa := &syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), InheritHandle: 1}
	// Explicit inherited handle list at every spawn; the unused ends never
	// enter either child. No path/name or guest process can open these pipes.
	if syscall.CreatePipe(&p.engineRead, &p.windowWrite, sa, 65536) != nil ||
	   syscall.CreatePipe(&p.windowRead, &p.engineWrite, sa, 65536) != nil {
		p.Close(); return nil
	}
	return p
}

func setPresentPipe(o *host.StartOptions, read, write syscall.Handle) {
	if o.Env == nil { o.Env = os.Environ() }
	o.Env=append(StripPresentPipeEnv(o.Env),presentPipeRead+"="+strconv.FormatUint(uint64(read),10),
		presentPipeWrite+"="+strconv.FormatUint(uint64(write),10))
	o.PresentPipeHandles=[]syscall.Handle{read,write}
}

func (p *PresentPipePair) Engine(o *host.StartOptions) { if p!=nil {setPresentPipe(o,p.engineRead,p.engineWrite)} }
func (p *PresentPipePair) Window(o *host.StartOptions) { if p!=nil {setPresentPipe(o,p.windowRead,p.windowWrite)} }
func closePresent(h *syscall.Handle) { if *h!=0 { syscall.CloseHandle(*h);*h=0 } }
func (p *PresentPipePair) CloseEngine() { if p!=nil {closePresent(&p.engineRead);closePresent(&p.engineWrite)} }
func (p *PresentPipePair) Close() { if p!=nil {p.CloseEngine();closePresent(&p.windowRead);closePresent(&p.windowWrite)} }
