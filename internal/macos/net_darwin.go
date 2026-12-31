//go:build darwin && cgo

package macos

/*
#include <sys/types.h>
#include <sys/socket.h>
#include <sys/socketvar.h>
#include <sys/sysctl.h>
#include <netinet/in.h>
#include <netinet/in_pcb.h>
#include <netinet/tcp.h>
#include <netinet/tcp_var.h>
#include <netinet/tcp_fsm.h>
#include <libproc.h>
#include <sys/proc_info.h>
#include <errno.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

struct modavd_tcp_listener {
    uint64_t socket;
    uint64_t generation;
    int port;
};

// The PCB table can be filtered by the kernel even on a successful read.
static int modavd_tcp_table(struct modavd_tcp_listener **out, size_t *count) {
    *out = NULL;
    *count = 0;
    const size_t limit = 128 * 1024 * 1024;
    size_t size = 0;
    if (sysctlbyname("net.inet.tcp.pcblist64", NULL, &size, NULL, 0) != 0)
        return errno;
    if (size < 2 * sizeof(struct xinpgen) || size > limit)
        return EPROTO;
    // Leave room for new sockets between the size query and the actual read.
    size_t extra = size / 4 + 64 * sizeof(struct xtcpcb64);
    size += extra < limit - size ? extra : limit - size;
    void *buffer = malloc(size);
    if (!buffer) return ENOMEM;
    if (sysctlbyname("net.inet.tcp.pcblist64", buffer, &size, NULL, 0) != 0) {
        int error = errno;
        free(buffer);
        // A short sysctl output buffer is retryable. Allocation failures are not.
        return error == ENOMEM ? EAGAIN : error;
    }
    if (size < 2 * sizeof(struct xinpgen)) {
        free(buffer);
        return EPROTO;
    }
    struct xinpgen first;
    memcpy(&first, buffer, sizeof(first));
    if (first.xig_len != sizeof(first)) {
        free(buffer);
        return EPROTO;
    }
    size_t capacity = (size - 2 * sizeof(first)) / sizeof(struct xtcpcb64);
    struct modavd_tcp_listener *rows = calloc(capacity ? capacity : 1, sizeof(*rows));
    if (!rows) {
        free(buffer);
        return ENOMEM;
    }
    size_t used = 0, offset = sizeof(first);
    int error = EPROTO;
    while (offset <= size - sizeof(uint32_t)) {
        uint32_t length;
        memcpy(&length, (char *)buffer + offset, sizeof(length));
        if (length == sizeof(struct xinpgen)) {
            if (length != size - offset) break;
            struct xinpgen last;
            memcpy(&last, (char *)buffer + offset, sizeof(last));
            error = first.xig_gen == last.xig_gen && first.xig_count == last.xig_count ? 0 : EAGAIN;
            break;
        }
        // These public SDK structures describe pcblist64, not the private _n ABI.
        // Reject a different ABI or a short table instead of silently skipping it.
        if (length != sizeof(struct xtcpcb64) || length > size - offset)
            break;
        struct xtcpcb64 tcp;
        memcpy(&tcp, (char *)buffer + offset, sizeof(tcp));
        offset += length;
        if (tcp.xt_inpcb.inp_gencnt > first.xig_gen) {
            error = EAGAIN;
            break;
        }
        if (tcp.t_state != TCPS_LISTEN) continue;
        struct xsocket64 *socket = &tcp.xt_inpcb.xi_socket;
        if (socket->xso_protocol != IPPROTO_TCP || socket->so_type != SOCK_STREAM ||
            (socket->xso_family != AF_INET && socket->xso_family != AF_INET6) ||
            tcp.xt_inpcb.inp_lport == 0 || used == capacity)
            break;
        rows[used++] = (struct modavd_tcp_listener){
            socket->xso_so, tcp.xt_inpcb.inp_gencnt, ntohs(tcp.xt_inpcb.inp_lport)
        };
    }
    free(buffer);
    if (error) {
        free(rows);
        return error;
    }
    *out = rows;
    *count = used;
    return 0;
}

// A descriptor can also reveal a listener omitted from the PCB snapshot.
// Missing descriptors never remove an entry from that snapshot.
static int modavd_tcp_process(int pid, int peer, struct modavd_tcp_listener **out, size_t *count) {
    *out = NULL;
    *count = 0;
    for (int attempt = 0; attempt < 4; attempt++) {
        errno = 0;
        int size = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, NULL, 0);
        if (size <= 0) return size == 0 && errno == 0 ? 0 : (errno ? errno : EIO);
        if (size % sizeof(struct proc_fdinfo) != 0 || size > 64 * 1024 * 1024)
            return EPROTO;
        size_t capacity = size / sizeof(struct proc_fdinfo) + 16;
        size_t bytes = capacity * sizeof(struct proc_fdinfo);
        struct proc_fdinfo *fds = malloc(bytes);
        if (!fds) return ENOMEM;
        errno = 0;
        size = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, (int)bytes);
        int error = errno;
        if (size <= 0 || size % sizeof(*fds) != 0) {
            free(fds);
            return error ? error : EIO;
        }
        if ((size_t)size >= bytes) {
            free(fds);
            continue;
        }
        size_t n = size / sizeof(*fds);
        struct modavd_tcp_listener *rows = calloc(n ? n : 1, sizeof(*rows));
        if (!rows) {
            free(fds);
            return ENOMEM;
        }
        size_t used = 0;
        for (size_t i = 0; i < n; i++) {
            if (fds[i].proc_fdtype != PROX_FDTYPE_SOCKET) continue;
            struct socket_fdinfo info;
            if (proc_pidfdinfo(pid, fds[i].proc_fd, PROC_PIDFDSOCKETINFO, &info, sizeof(info)) != sizeof(info))
                continue;
            if (info.psi.soi_kind != SOCKINFO_TCP || info.psi.soi_type != SOCK_STREAM ||
                info.psi.soi_protocol != IPPROTO_TCP ||
                (info.psi.soi_family != AF_INET && info.psi.soi_family != AF_INET6) ||
                info.psi.soi_proto.pri_tcp.tcpsi_state != (peer ? TSI_S_ESTABLISHED : TSI_S_LISTEN))
                continue;
            struct in_sockinfo *in = &info.psi.soi_proto.pri_tcp.tcpsi_ini;
            if (peer && (info.psi.soi_family != AF_INET || ntohs(in->insi_fport) != peer ||
                in->insi_laddr.ina_46.i46a_addr4.s_addr != htonl(INADDR_LOOPBACK) ||
                in->insi_faddr.ina_46.i46a_addr4.s_addr != htonl(INADDR_LOOPBACK))) continue;
            if (in->insi_lport == 0) continue;
            rows[used++] = (struct modavd_tcp_listener){
                info.psi.soi_so, in->insi_gencnt, ntohs((uint16_t)in->insi_lport)
            };
        }
        free(fds);
        *out = rows;
        *count = used;
        return 0;
    }
    return EAGAIN;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"sort"
	"syscall"
	"time"
	"unsafe"

	"modavd/internal/errs"
)

type darwinTCPListener struct {
	socket, generation uint64
	port               int
}

func darwinTCPTable() ([]darwinTCPListener, error) {
	var rows *C.struct_modavd_tcp_listener
	var count C.size_t
	if code := C.modavd_tcp_table(&rows, &count); code != 0 {
		err := syscall.Errno(code)
		return nil, errs.Wrap(errs.Internal, err, "无法读取本机端口的使用情况").WithOutput(fmt.Sprintf("读不到完整的系统 TCP 监听表: %v", err))
	}
	defer C.free(unsafe.Pointer(rows))
	result := make([]darwinTCPListener, 0, int(count))
	for _, row := range unsafe.Slice(rows, int(count)) {
		result = append(result, darwinTCPListener{uint64(row.socket), uint64(row.generation), int(row.port)})
	}
	return result, nil
}

// Retry a changing snapshot only. The deadline limits scheduling retries,
// not the duration of a kernel call. Never return an incomplete snapshot.
func stableTCPTable(read func() ([]darwinTCPListener, error)) ([]darwinTCPListener, error) {
	deadline := time.Now().Add(100 * time.Millisecond)
	rows, err := read()
	for _, delay := range [...]time.Duration{time.Millisecond, 4 * time.Millisecond, 16 * time.Millisecond} {
		if !errors.Is(err, syscall.EAGAIN) || time.Until(deadline) <= delay {
			break
		}
		time.Sleep(delay)
		rows, err = read()
	}
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// A process may disappear or deny access. Such descriptors cannot augment
// the PCB view, but never discard a listener already seen in that view.
func visitTCPDescriptors(pid uint32, visit func(darwinTCPListener)) error {
	return visitTCPSockets(pid, 0, visit)
}

// AcceptedLoopback verifies the actual established server endpoint before
// sending the isolated home credential. A listening socket alone is insufficient.
func AcceptedLoopback(pid uint32, created uint64, port, peer int) bool {
	if peer < 1 || peer > 65535 || port < 1 || port > 65535 || created == 0 {
		return false
	}
	p, ok := FindProcess(pid)
	if !ok || p.Created != created {
		return false
	}
	found := false
	err := visitTCPSockets(pid, peer, func(row darwinTCPListener) { found = found || row.port == port })
	p, ok = FindProcess(pid)
	return err == nil && found && ok && p.Created == created
}

func visitTCPSockets(pid uint32, peer int, visit func(darwinTCPListener)) error {
	var found *C.struct_modavd_tcp_listener
	var count C.size_t
	if code := C.modavd_tcp_process(C.int(pid), C.int(peer), &found, &count); code != 0 {
		if code == C.ENOMEM {
			return errs.Wrap(errs.Internal, syscall.ENOMEM, "无法读取程序正在使用的网络端口").WithOutput(fmt.Sprintf("读不到进程 %d 的 TCP 监听端口: %v", pid, syscall.ENOMEM))
		}
		return nil
	}
	if found != nil {
		defer C.free(unsafe.Pointer(found))
	}
	for _, row := range unsafe.Slice(found, int(count)) {
		visit(darwinTCPListener{uint64(row.socket), uint64(row.generation), int(row.port)})
	}
	return nil
}

type tcpOwners map[darwinTCPListener]map[uint32]bool

func (owners tcpOwners) observe(row darwinTCPListener, pid uint32) {
	if owners[row] == nil {
		owners[row] = map[uint32]bool{}
	}
	if pid != 0 && row.socket != 0 && row.generation != 0 {
		owners[row][pid] = true
	}
}

func (owners tcpOwners) observeProcess(process Process, ports map[int]bool) error {
	// Check identity once on the first match. If the process has gone or
	// its PID was reused, ignore its descriptors and keep the PCB snapshot.
	checked, valid := false, false
	return visitTCPDescriptors(process.PID, func(row darwinTCPListener) {
		if ports != nil && !ports[row.port] {
			return
		}
		if !checked {
			_, err := process.checkedInfo()
			checked, valid = true, err == nil
		}
		if valid {
			owners.observe(row, process.PID)
		}
	})
}

// The system PCB list can omit another process's listening socket, even
// when libproc exposes its descriptor. Keep the union, matching by socket
// and generation as well as port. An unknown owner still blocks adoption.
func darwinTCPOwners(ports map[int]bool) (tcpOwners, error) {
	rows, err := stableTCPTable(darwinTCPTable)
	if err != nil {
		return nil, err
	}
	owners := make(tcpOwners)
	for _, row := range rows {
		if ports == nil || ports[row.port] {
			owners.observe(row, 0)
		}
	}
	processes, err := ListProcesses()
	if err != nil {
		return nil, err
	}
	for _, process := range processes {
		if err := owners.observeProcess(process, ports); err != nil {
			return nil, err
		}
	}
	return owners, nil
}

// Listeners reports visible IPv4/IPv6 TCP listeners without connecting. PID is
// zero when its owner cannot be read; that row still represents an occupied port.
// A shared socket may have more than one owner and therefore more than one row.
func Listeners() ([]Listener, error) {
	owners, err := darwinTCPOwners(nil)
	if err != nil {
		return nil, err
	}
	var result []Listener
	for row := range owners {
		if len(owners[row]) == 0 {
			result = append(result, Listener{Port: row.port})
			continue
		}
		for pid := range owners[row] {
			result = append(result, Listener{Port: row.port, PID: pid})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Port != result[j].Port {
			return result[i].Port < result[j].Port
		}
		return result[i].PID < result[j].PID
	})
	return result, nil
}

// ListenerPID requires one known PID across all sockets listening on port.
// Incomplete ownership is an error: the ADB caller must not adopt an unknown
// service merely because a TCP socket exists. ok=false means no visible listener.
func ListenerPID(port int) (pid uint32, ok bool, err error) {
	owners, err := darwinTCPOwners(map[int]bool{port: true})
	if err != nil {
		return 0, false, err
	}
	return owners.listenerPID(port)
}

func (owners tcpOwners) listenerPID(port int) (pid uint32, ok bool, err error) {
	for row := range owners {
		if row.port != port {
			continue
		}
		if len(owners[row]) != 1 {
			return 0, true, errs.Newf(errs.Internal, "端口 %d 正在使用，无法确认是哪个程序占用的", port)
		}
		for owner := range owners[row] {
			if pid != 0 && pid != owner {
				return 0, true, errs.Newf(errs.Internal, "有多个程序在使用端口 %d，无法确定应连接哪一个", port)
			}
			pid = owner
		}
	}
	return pid, pid != 0, nil
}

// BusyPorts returns sorted, distinct ports visible in the PCB snapshot or
// readable process descriptors. A listener hidden from both can go undetected.
func BusyPorts(ports []int) ([]int, error) {
	if len(ports) == 0 {
		return []int{}, nil
	}
	rows, err := stableTCPTable(darwinTCPTable)
	if err != nil {
		return nil, err
	}
	wanted := make(map[int]bool, len(ports))
	for _, port := range ports {
		wanted[port] = true
	}
	result := make([]int, 0, len(wanted))
	observe := func(row darwinTCPListener) {
		if wanted[row.port] {
			delete(wanted, row.port)
			result = append(result, row.port)
		}
	}
	for _, row := range rows {
		observe(row)
	}
	if len(wanted) != 0 {
		ids, err := listPIDs()
		if err != nil {
			return nil, err
		}
		for _, pid := range ids {
			if pid <= 0 {
				continue
			}
			if err := visitTCPDescriptors(uint32(pid), observe); err != nil {
				return nil, err
			}
			if len(wanted) == 0 {
				break
			}
		}
	}
	sort.Ints(result)
	return result, nil
}
