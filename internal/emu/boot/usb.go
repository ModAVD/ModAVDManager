package boot

import (
	"context"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
)

type USBRequest struct {
	Index                       int
	Serial                      string
	Budget, Poll, RegisterEvery time.Duration
}

type USBBackend struct {
	CheckProcess func() error
	Heartbeat    func()
	Probe        func(context.Context) adb.Result
	Register     func(context.Context) bool
	OnTimeout    func()
}

// On a fresh Play image system_server can start adbd with USB still at mtp.
// sys.boot_completed is already 1. Switching to adb then kills that adbd and
// its shells, sometimes in the middle of pulling linker64 or installing the
// module. Probe only: after an install has started it is unsafe to replay it.
const USBProbe = `getprop sys.boot_completed && cat /proc/sys/kernel/random/boot_id &&
cfg=$(getprop sys.usb.config) && state=$(getprop sys.usb.state) && echo "usb=$cfg/$state"`

// The boot completion probe may have used the last of the launch budget.
// Allow at least one private ADB probe, but never use the full boot timeout.
func USBBudget(remaining, probeMin, limit time.Duration) time.Duration {
	return min(max(remaining, probeMin), limit)
}

type usbTransport struct {
	bootID  string
	sawNone bool
}

func hasUSBADB(value string) bool {
	for function := range strings.SplitSeq(value, ",") {
		if function == "adb" {
			return true
		}
	}
	return false
}

// USB readiness is a timing hint, not proof of installation. In particular,
// a long mtp-only phase is not proof the first USB switch is done. A brief
// none reset needs a second successful reading on the same boot to pass.
func (s *usbTransport) observe(r adb.Result) (ready, replaced bool) {
	sawNone := s.sawNone
	s.sawNone = false // an interrupted or partial probe breaks continuity
	lines := contract.OutputLines(r.Out)
	if r.Code != 0 || len(lines) != 3 || lines[0] != "1" || !contract.IsBootID(lines[1]) {
		return false, false
	}
	if s.bootID != "" && s.bootID != lines[1] {
		return false, true
	}
	s.bootID = lines[1]
	usb, ok := strings.CutPrefix(lines[2], "usb=")
	cfg, state, pair := strings.Cut(usb, "/")
	if !ok || !pair {
		return false, false
	}
	if hasUSBADB(cfg) && hasUSBADB(state) {
		return true, false
	}
	s.sawNone = cfg == "none" && state == "none"
	return s.sawNone && sawNone, false
}

// WaitUSB watches already authorized transport evidence. It never runs or retries a guest setup action.
func WaitUSB(parent context.Context, req USBRequest, backend USBBackend) error {
	ctx, cancel := context.WithTimeout(parent, req.Budget)
	defer cancel()
	var transport usbTransport
	var lastRegister time.Time
	for ctx.Err() == nil {
		if err := backend.CheckProcess(); err != nil {
			return err
		}
		if backend.Heartbeat != nil {
			backend.Heartbeat()
		}
		r := backend.Probe(ctx)
		if err := contextError(parent); err != nil {
			return err
		}
		if err := backend.CheckProcess(); err != nil {
			return err
		}
		ready, replaced := transport.observe(r)
		if replaced {
			return errs.Newf(errs.LaunchFailed, "实例 %d 在初始化前重新启动，请重试", req.Index)
		}
		if ready {
			return nil
		}
		if ctx.Err() != nil {
			break
		}
		if r.Code != 0 && adb.DeviceMissing(req.Serial, r.Out) && time.Since(lastRegister) >= req.RegisterEvery {
			lastRegister = time.Now()
			if backend.Register(ctx) {
				continue
			}
		}
		if !sleep(ctx, req.Poll) {
			break
		}
	}
	if err := contextError(parent); err != nil {
		return err
	}
	if err := backend.CheckProcess(); err != nil {
		return err
	}
	// Some images never publish a matching USB state over a working private
	// connection. This deadline only ends the readiness hint. The subsequent
	// first-boot commands keep their own identity, result and content checks.
	backend.OnTimeout()
	return nil
}
