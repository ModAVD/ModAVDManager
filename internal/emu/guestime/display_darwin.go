//go:build darwin && arm64 && cgo

package guestime

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/adb"
	"modavd/internal/root"
	"modavd/internal/typing"
)

// A re-exec survives a CLI that exits after Attach. The initial binding goes
// over the private pair before the window inherits its end, never in argv.
type relayBinding struct {
	Root         string
	Index        int
	Launch, Boot string
	QEMU         root.NextProcess
}

func DisplayRelay(r *root.Root, lease root.NextLease) (*os.File, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(relayBinding{r.Dir, lease.Instance, lease.LaunchID, lease.BootID, lease.QEMU})
	if err != nil || len(data) > 8192 {
		return nil, errPeer
	}
	syscall.ForkLock.RLock()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	local := os.NewFile(uintptr(fds[0]), "ime-commits")
	remote := os.NewFile(uintptr(fds[1]), "ime-service")
	defer remote.Close()
	p, err := os.StartProcess(exe, []string{exe, DisplayRelayArg}, &os.ProcAttr{
		Dir: "/", Env: []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"},
		Files: []*os.File{nil, nil, nil, remote},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		local.Close()
		return nil, err
	}
	go func() { _, _ = p.Wait() }()
	packet := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	packet = append(packet, data...)
	if n, err := local.Write(packet); err != nil || n != len(packet) {
		local.Close()
		return nil, errPeer
	}
	return local, nil
}

func RunDisplayRelay() int {
	if len(os.Args) != 2 || os.Args[1] != DisplayRelayArg || !validDigest(DarwinIMESHA256) {
		return 1
	}
	file := os.NewFile(3, "ime-service")
	conn, err := net.FileConn(file)
	file.Close()
	if err != nil {
		return 1
	}
	defer conn.Close()
	local, ok := conn.(*net.UnixConn)
	if !ok || local.LocalAddr().Network() != "unix" {
		return 1
	}
	local.SetDeadline(time.Now().Add(5 * time.Second))
	var size [4]byte
	if _, err = io.ReadFull(conn, size[:]); err != nil {
		return 1
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > 8192 {
		return 1
	}
	data := make([]byte, n)
	var b relayBinding
	if _, err = io.ReadFull(conn, data); err != nil || json.Unmarshal(data, &b) != nil || !root.ValidIndex(b.Index) {
		return 1
	}
	r, err := root.New(b.Root)
	if err != nil || !r.DarwinSharedVideo() {
		return 1
	}
	same := func() bool {
		l, err := r.ReadNextLease(b.Index)
		return err == nil && l.Phase == "ready" && l.LaunchID == b.Launch && l.BootID == b.Boot && l.QEMU == b.QEMU
	}
	if !same() {
		return 1
	}
	sessions := Sessions{Verify: func(i, port int, serial string) bool {
		return same() && adb.VerifyNextInput(r, i, port, serial)
	}}
	defer sessions.Close(b.Index)
	local.SetDeadline(time.Time{})
	err = serveCommits(local, func(op typing.Op) byte {
		if !same() {
			return commitUnavailable
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err := sessions.Send(ctx, b.Index, r.AdbServerPort(), r.Ports().Serial(b.Index), []typing.Op{op})
		switch {
		case err == nil:
			return commitOK
		case errors.Is(err, ErrNoField):
			return commitNoFocus
		case errors.Is(err, ErrInUse), errors.Is(err, errPeer):
			return commitUnavailable
		default:
			return commitUnconfirmed
		}
	})
	if err != io.EOF {
		return 1
	}
	return 0
}
