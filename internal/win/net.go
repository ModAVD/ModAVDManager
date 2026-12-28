//go:build windows

package win

import (
	"encoding/binary"
	"fmt"
	"sort"
	"sync"
	"syscall"
	"unsafe"

	"modavd/internal/errs"
)

const (
	afInet                   = 2
	afInet6                  = 23
	tcpTableOwnerPIDListener = 3 // TCP_TABLE_CLASS TCP_TABLE_OWNER_PID_LISTENER
	mibTCPStateListen        = 2
	errorInsufficientBuffer  = 122
	errorNotSupported        = 50

	// MIB_TCPROW_OWNER_PID: dwState, dwLocalAddr, dwLocalPort, dwRemoteAddr, dwRemotePort, dwOwningPid.
	tcp4RowSize, tcp4State, tcp4Port, tcp4PID = 24, 0, 8, 20
	// MIB_TCP6ROW_OWNER_PID: ucLocalAddr[16], dwLocalScopeId, dwLocalPort, ucRemoteAddr[16], dwRemoteScopeId,
	// dwRemotePort, dwState, dwOwningPid.
	tcp6RowSize, tcp6State, tcp6Port, tcp6PID = 56, 48, 20, 52
)

// tcpTable is the raw GetExtendedTcpTable result for one address family (the table can grow between the size query
// and the read, hence the loop).
func tcpTable(af uintptr, buf []byte) ([]byte, error) {
	if err := procGetExtendedTcpTable.Find(); err != nil {
		return nil, err
	}
	size := uint32(len(buf))
	for range 8 {
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0,
			af, tcpTableOwnerPIDListener, 0)
		switch r {
		case 0:
			return buf, nil
		case errorInsufficientBuffer:
			size += 4 << 10
			buf = make([]byte, size)
		default:
			return nil, syscall.Errno(r)
		}
	}
	return nil, syscall.Errno(errorInsufficientBuffer)
}

// parseTCPTable reads the rows of a MIB_TCPTABLE_OWNER_PID / MIB_TCP6TABLE_OWNER_PID (dwNumEntries, then the rows
// from offset 4). The port is in network byte order in the low 16 bits of dwLocalPort.
//
// Every row counts: the class asked for, TCP_TABLE_OWNER_PID_LISTENER, holds listening endpoints only. A row whose
// dwState is not MIB_TCP_STATE_LISTEN is kept all the same, and its state remembered (OddListenerState). This used to
// drop such rows. On a user's Windows 10.0.26300 the private adb server listened on its port for half an hour, the
// emulator registered with it, and modavd kept seeing nothing there and starting servers; collect-info, which reads
// the same table without that check, listed the server.
func parseTCPTable(buf []byte, rowSize, stateOff, portOff, pidOff int, visit func(Listener)) {
	if len(buf) < 4 {
		return
	}
	n := int(binary.LittleEndian.Uint32(buf))
	for i := 0; i < n; i++ {
		row := 4 + i*rowSize
		if row+rowSize > len(buf) {
			break
		}
		v := binary.LittleEndian.Uint32(buf[row+portOff:])
		l := Listener{
			Port: int(v&0xff)<<8 | int(v>>8&0xff),
			PID:  binary.LittleEndian.Uint32(buf[row+pidOff:]),
		}
		if state := binary.LittleEndian.Uint32(buf[row+stateOff:]); state != mibTCPStateListen {
			oddStates.Store(l.Port, state)
		}
		visit(l)
	}
}

// oddStates: port -> the last dwState other than MIB_TCP_STATE_LISTEN a listener table row of that port had.
var oddStates sync.Map

// OddListenerState is the dwState other than MIB_TCP_STATE_LISTEN (2) the system listener table has shown for port
// since this process started, if any (the row counted as listening all the same, see parseTCPTable).
func OddListenerState(port int) (uint32, bool) {
	v, ok := oddStates.Load(port)
	if !ok {
		return 0, false
	}
	return v.(uint32), true
}

// Listeners is every LISTEN socket, TCP over IPv4 and IPv6 (GetExtendedTcpTable TCP_TABLE_OWNER_PID_LISTENER), like
// psutil.net_connections(kind="tcp") filtered to LISTEN. Reads the table only; never connects.
func Listeners() ([]Listener, error) {
	var out []Listener
	if err := visitListeners(func(l Listener) { out = append(out, l) }); err != nil {
		return nil, err
	}
	return out, nil
}

// Pool only fixed-size scratch space. A large table uses a temporary allocation.
// No row or listener identity is cached between probes.
type listenerBuffer [16 << 10]byte

var listenerBuffers = sync.Pool{New: func() any { return new(listenerBuffer) }}

func visitListeners(visit func(Listener)) error {
	scratch := listenerBuffers.Get().(*listenerBuffer)
	defer listenerBuffers.Put(scratch)
	buf, err := tcpTable(afInet, scratch[:])
	if err != nil {
		return errs.Wrap(errs.Internal, err, "无法读取本机端口的使用情况").WithOutput(fmt.Sprintf("读不到系统的 TCP 监听表: %v", err))
	}
	parseTCPTable(buf, tcp4RowSize, tcp4State, tcp4Port, tcp4PID, visit)
	buf, err = tcpTable(afInet6, scratch[:])
	if err != nil {
		// A host without IPv6 has no table for it; anything else is a real failure.
		if err == syscall.Errno(errorNotSupported) || err == errorInvalidParameter {
			return nil
		}
		return errs.Wrap(errs.Internal, err, "无法读取本机端口的使用情况").WithOutput(fmt.Sprintf("读不到系统的 TCP（IPv6）监听表: %v", err))
	}
	parseTCPTable(buf, tcp6RowSize, tcp6State, tcp6Port, tcp6PID, visit)
	return nil
}

// ListenerPID: who listens on port. ok=false when nobody does.
func ListenerPID(port int) (pid uint32, ok bool, err error) {
	// Keep the first match, including IPv4 precedence. Both tables still
	// contribute errors and unusual listener states.
	err = visitListeners(func(l Listener) {
		if !ok && l.Port == port {
			pid, ok = l.PID, true
		}
	})
	if err != nil {
		return 0, false, err
	}
	return pid, ok, nil
}

// BusyPorts returns the sorted subset of ports somebody listens on.
func BusyPorts(ports []int) ([]int, error) {
	ls, err := Listeners()
	if err != nil {
		return nil, err
	}
	wanted := map[int]bool{}
	for _, p := range ports {
		wanted[p] = true
	}
	busy := map[int]bool{}
	for _, l := range ls {
		if wanted[l.Port] {
			busy[l.Port] = true
		}
	}
	out := make([]int, 0, len(busy))
	for p := range busy {
		out = append(out, p)
	}
	sort.Ints(out)
	return out, nil
}
