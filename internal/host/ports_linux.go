//go:build linux && amd64

package host

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"modavd/internal/errs"
)

// Listener is a listening TCP socket; PID is zero when ownership is unreadable.
type Listener struct {
	Port int
	PID  uint32
}

// OddListenerState reports a Windows TCP table peculiarity only.
func OddListenerState(int) (uint32, bool) { return 0, false }

type linuxListener struct {
	port   int
	socket string // socket:[inode], as used in /proc/<pid>/fd
}

// The kernel reports sockets independently of access to the owner's file
// descriptors. Never drop an occupied port just because the PID is hidden.
func readTCPTable(r io.Reader, wanted map[int]bool) ([]linuxListener, error) {
	sc := bufio.NewScanner(r)
	if !sc.Scan() || !strings.Contains(sc.Text(), "local_address") {
		return nil, syscall.EPROTO
	}
	var rows []linuxListener
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 {
			return nil, syscall.EPROTO
		}
		if fields[3] != "0A" { // TCP_LISTEN
			continue
		}
		_, hex, ok := strings.Cut(fields[1], ":")
		port, err := strconv.ParseUint(hex, 16, 16)
		if !ok || err != nil || port == 0 {
			return nil, syscall.EPROTO
		}
		if wanted != nil && !wanted[int(port)] {
			continue
		}
		rows = append(rows, linuxListener{int(port), "socket:[" + fields[9] + "]"})
	}
	return rows, sc.Err()
}

func linuxTCPTable(wanted map[int]bool) ([]linuxListener, error) {
	var rows []linuxListener
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(path)
		if path == "/proc/net/tcp6" && errors.Is(err, os.ErrNotExist) {
			continue // kernel without IPv6
		}
		if err == nil {
			var table []linuxListener
			table, err = readTCPTable(f, wanted)
			f.Close()
			rows = append(rows, table...)
		}
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, fmt.Sprintf("读不到系统的 TCP 监听表: %v", err))
		}
	}
	return rows, nil
}

// BusyPorts needs only the TCP table. Do not walk processes for a port preflight.
func BusyPorts(ports []int) ([]int, error) {
	if len(ports) == 0 {
		return []int{}, nil
	}
	wanted := make(map[int]bool, len(ports))
	for _, port := range ports {
		wanted[port] = true
	}
	rows, err := linuxTCPTable(wanted)
	if err != nil {
		return nil, err
	}
	busy := make([]int, 0, len(rows))
	for _, row := range rows {
		busy = append(busy, row.port)
	}
	slices.Sort(busy)
	return slices.Compact(busy), nil
}

type linuxSocketOwners map[string]map[uint32]bool

func (owners linuxSocketOwners) observe(p Process) {
	dir := procFile(p.PID, "fd")
	fds, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, fd := range fds {
		socket, err := os.Readlink(filepath.Join(dir, fd.Name()))
		if err != nil || owners[socket] == nil || owners[socket][p.PID] {
			continue
		}
		if _, err := p.checkedStat(); err != nil {
			return // PID reused or process gone
		}
		owners[socket][p.PID] = true
	}
}

func linuxListeners(wanted map[int]bool) ([]Listener, error) {
	rows, err := linuxTCPTable(wanted)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	processes, err := ListProcesses()
	if err != nil {
		return nil, err
	}
	owners := make(linuxSocketOwners, len(rows))
	for _, row := range rows {
		owners[row.socket] = make(map[uint32]bool)
	}
	for _, p := range processes {
		owners.observe(p)
	}
	var result []Listener
	for _, row := range rows {
		if len(owners[row.socket]) == 0 {
			result = append(result, Listener{Port: row.port})
		}
		for pid := range owners[row.socket] {
			result = append(result, Listener{Port: row.port, PID: pid})
		}
	}
	return result, nil
}

// Listeners reports IPv4 and IPv6 listeners without opening a connection.
func Listeners() ([]Listener, error) { return linuxListeners(nil) }

// ListenerPID requires one known owner across all sockets for the port.
// Neither a shared socket nor an unreadable owner can authorize ADB adoption.
func ListenerPID(port int) (uint32, bool, error) {
	rows, err := linuxListeners(map[int]bool{port: true})
	if err != nil {
		return 0, false, err
	}
	return uniqueListenerPID(port, rows)
}

func uniqueListenerPID(port int, rows []Listener) (uint32, bool, error) {
	var pid uint32
	for _, row := range rows {
		if row.PID == 0 {
			return 0, true, errs.Newf(errs.Internal, "TCP 端口 %d 已被占用，但无法确认唯一的所属进程", port)
		}
		if pid != 0 && pid != row.PID {
			return 0, true, errs.Newf(errs.Internal, "TCP 端口 %d 由多个进程监听，无法确认唯一的所属进程", port)
		}
		pid = row.PID
	}
	return pid, pid != 0, nil
}
