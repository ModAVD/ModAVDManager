//go:build darwin && cgo

package adb

import (
	"bytes"
	"context"
	"net"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/macos"
	"modavd/internal/root"
)

// OpenNextConsole is only for the patched Next console. Use the same pinned
// lease and private HOME as the running instance. No host HOME fallback.
func OpenNextConsole(ctx context.Context, r *root.Root, i, port int, timeout time.Duration) (*ConsoleConn, error) {
	if r == nil || !r.DarwinSharedVideo() || !root.ValidIndex(i) || r.Ports().Console(i) != port {
		return nil, nextIdentityError()
	}
	lease, err := r.ReadNextLease(i)
	if err != nil || lease.Phase != "ready" || lease.Console != port {
		return nil, nextIdentityError()
	}
	p, ok := identityProcess(lease.QEMU.PID)
	if !ok || p.Created != lease.QEMU.Created {
		return nil, nextIdentityError()
	}
	if _, ok := NextRuntimeOf(r, p, i); !ok {
		return nil, nextIdentityError()
	}
	return openConsole(ctx, port, timeout, func(c net.Conn) ([]byte, error) {
		local, ok := c.LocalAddr().(*net.TCPAddr)
		if !ok || !local.IP.IsLoopback() ||
			!macos.AcceptedLoopback(lease.Launcher.PID, lease.Launcher.Created, port, local.Port) {
			return nil, nextIdentityError()
		}
		parent, err := r.OpenNextHome()
		if err != nil {
			return nil, nextIdentityError()
		}
		defer unix.Close(parent)
		raw, err := macos.ReadPrivateAt(parent, consoleTokenFile, 255)
		token := bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r"))
		if err != nil || !validConsoleToken(token) {
			clear(raw)
			return nil, nextIdentityError()
		}
		return token, nil
	})
}

func validConsoleToken(token []byte) bool {
	for _, c := range token {
		if c < 33 || c > 126 {
			return false
		}
	}
	return len(token) > 0 && len(token) <= 255
}
