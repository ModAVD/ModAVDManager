//go:build darwin && cgo

package adb

/*
#include <fcntl.h>
#include <spawn.h>
#include <sys/socket.h>
#include <unistd.h>

// A TCP half-close terminates the adb shell. Give the window only the
// read side of a local stream, with a fixed, session-independent copier.
// No shell, inherited environment, writable adb FD or control channel.
static int relay_heartbeat(int input, int output) {
	struct timeval timeout = {5, 0};
	if (fcntl(input, F_SETFL, 0) < 0 ||
		setsockopt(input, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof(timeout)) ||
		setsockopt(output, SOL_SOCKET, SO_SNDTIMEO, &timeout, sizeof(timeout))) return -1;
	posix_spawn_file_actions_t files;
	posix_spawnattr_t attr;
	if (posix_spawn_file_actions_init(&files)) return -1;
	if (posix_spawnattr_init(&attr)) {
		posix_spawn_file_actions_destroy(&files);
		return -1;
	}
	char *args[] = {"/bin/cat", "-u", NULL};
	char *env[] = {NULL};
	pid_t pid = -1;
	if (posix_spawnattr_setflags(&attr, POSIX_SPAWN_CLOEXEC_DEFAULT | POSIX_SPAWN_SETSID) ||
		posix_spawn_file_actions_adddup2(&files, input, STDIN_FILENO) ||
		posix_spawn_file_actions_adddup2(&files, output, STDOUT_FILENO) ||
		posix_spawn_file_actions_addopen(&files, STDERR_FILENO, "/dev/null", O_WRONLY, 0) ||
		posix_spawn(&pid, args[0], &files, &attr, args, env)) pid = -1;
	posix_spawnattr_destroy(&attr);
	posix_spawn_file_actions_destroy(&files);
	return pid;
}
*/
import "C"

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// P37 mksh returns >128 on a read timeout. Any input or EOF stops the
// loop. Legacy shell: can silently buffer several more writes after close.
// Only the selected shell's read-only stdout frames cross the local relay.
const heartbeatCommand = "shell,v2,raw:while cat /proc/sys/kernel/random/boot_id; do read -t 1 unused; rc=$?; [ $rc -gt 128 ] || exit; done"

// Read one complete boot ID, leaving the stream at a v2 frame boundary.
func firstBeat(r io.Reader, boot string) bool {
	var header [5]byte
	var line [37]byte
	for offset := 0; offset < len(line); {
		if _, err := io.ReadFull(r, header[:]); err != nil || header[0] != 1 {
			return false
		}
		n := int(binary.LittleEndian.Uint32(header[1:]))
		if n <= 0 || n > len(line)-offset {
			return false
		}
		if _, err := io.ReadFull(r, line[offset:offset+n]); err != nil {
			return false
		}
		offset += n
	}
	return line[36] == '\n' && string(line[:36]) == boot
}

func heartbeatRequest(conn net.Conn, service string) bool {
	if _, err := fmt.Fprintf(conn, "%04x%s", len(service), service); err != nil {
		return false
	}
	var code [4]byte
	_, err := io.ReadFull(conn, code[:])
	return err == nil && string(code[:]) == "OKAY"
}

func heartbeatDial(ctx context.Context, port int, owned func() bool) (*net.TCPConn, error) {
	if port < 1024 || port == 5037 || port > 65535 || !owned() {
		return nil, nextIdentityError()
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, nextIdentityError()
	}
	end := time.Now().Add(3 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(end) {
		end = dl
	}
	if !owned() || c.SetDeadline(end) != nil {
		c.Close()
		return nil, nextIdentityError()
	}
	return c.(*net.TCPConn), nil
}

func transportID(rows, serial string) string {
	id := ""
	for line := range strings.SplitSeq(rows, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != serial {
			continue
		}
		if len(f) < 3 || f[1] != "device" || id != "" {
			return ""
		}
		for _, field := range f[2:] {
			if v, ok := strings.CutPrefix(field, "transport_id:"); ok {
				n, err := strconv.ParseUint(v, 10, 64)
				if err != nil || n == 0 || id != "" || strconv.FormatUint(n, 10) != v {
					return ""
				}
				id = v
			}
		}
		if id == "" {
			return ""
		}
	}
	return id
}

func heartbeatRelay(input *os.File) (*os.File, error) {
	syscall.ForkLock.RLock()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.CloseOnExec(pair[0])
		unix.CloseOnExec(pair[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nextIdentityError()
	}
	defer unix.Close(pair[1])
	if unix.Shutdown(pair[0], unix.SHUT_WR) != nil {
		unix.Close(pair[0])
		return nil, nextIdentityError()
	}
	pid := int(C.relay_heartbeat(C.int(input.Fd()), C.int(pair[1])))
	if pid <= 0 {
		unix.Close(pair[0])
		return nil, nextIdentityError()
	}
	go func() {
		for {
			if _, err := syscall.Wait4(pid, nil, 0, nil); err != syscall.EINTR {
				return
			}
		}
	}()
	return os.NewFile(uintptr(pair[0]), "boot-heartbeat"), nil
}

func openHeartbeat(ctx context.Context, port int, serial, boot string, owned func() bool) (*os.File, error) {
	list, err := heartbeatDial(ctx, port, owned)
	if err != nil {
		return nil, err
	}
	defer list.Close()
	stopList := context.AfterFunc(ctx, func() { list.Close() })
	defer stopList()
	if !heartbeatRequest(list, "host:devices-l") {
		return nil, nextIdentityError()
	}
	rows, err := readHexPrefixed(list)
	if err != nil {
		return nil, nextIdentityError()
	}
	id := transportID(rows, serial)
	if id == "" {
		return nil, nextIdentityError()
	}
	stream, err := heartbeatDial(ctx, port, owned)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	defer stop()
	if !heartbeatRequest(stream, "host:transport-id:"+id) || !owned() ||
		!heartbeatRequest(stream, heartbeatCommand) {
		return nil, nextIdentityError()
	}
	// Consume exactly the first line. Never transfer an unselected smart
	// socket, an unconfirmed command, or a transport from a different boot.
	if !firstBeat(stream, boot) || !owned() || ctx.Err() != nil {
		return nil, nextIdentityError()
	}
	input, err := stream.File()
	if err != nil {
		return nil, nextIdentityError()
	}
	defer input.Close()
	stream.Close()
	return heartbeatRelay(input)
}

// Heartbeat is bound to the verified Manager server and exact QEMU from
// this NextSession. It never starts adb or selects a transport by serial.
func (s *NextSession) Heartbeat(ctx context.Context, boot string) (*os.File, error) {
	r := s.client.Root
	return openHeartbeat(ctx, r.AdbServerPort(), r.Ports().Serial(s.index), boot, s.valid)
}
