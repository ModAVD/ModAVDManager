//go:build windows

package win

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Network is what Windows knows of the network a network adapter is connected to.
type Network struct {
	Adapter string // the adapter's GUID as GetAdaptersAddresses writes it: {XXXXXXXX-…}, upper case
	ID      string // Windows' own GUID of the network, in the same form: the same every time the computer is back in it
	Name    string
	Public  bool // 公用: the user, or Windows by itself, does not trust the others in it
}

var (
	networkClass   = syscall.GUID{Data1: 0xdcb00c01, Data2: 0x570f, Data3: 0x4a9b, Data4: [8]byte{0x8d, 0x69, 0x19, 0x9f, 0xdb, 0xa5, 0x72, 0x3b}}
	networkManager = syscall.GUID{Data1: 0xdcb00000, Data2: 0x570f, Data3: 0x4a9b, Data4: [8]byte{0x8d, 0x69, 0x19, 0x9f, 0xdb, 0xa5, 0x72, 0x3b}}
	sysFreeString  = syscall.NewLazyDLL("oleaut32.dll").NewProc("SysFreeString")
	networksAsked  atomic.Bool
)

// Networks asks the Network List Manager (netlistmgr.h) for the networks this computer is connected to. A service answers,
// so it waits no longer than limit, and does not ask again while an earlier question is still open.
func Networks(limit time.Duration) ([]Network, error) { return networksBy(networks, limit) }

func networksBy(ask func() ([]Network, error), limit time.Duration) ([]Network, error) {
	if !networksAsked.CompareAndSwap(false, true) {
		return nil, errors.New("network list: an earlier request has not been answered")
	}
	type answer struct {
		list []Network
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		list, err := ask()
		networksAsked.Store(false) // before the answer: whoever has it may ask again at once
		done <- answer{list, err}
	}()
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case a := <-done:
		return a.list, a.err
	case <-t.C:
		return nil, errors.New("network list: no answer in time")
	}
}

// comObject is any COM object: methods are called by their place in netlistmgr.idl, after the three of IUnknown and the
// four of IDispatch.
type comObject struct{ methods *[19]uintptr }

const (
	comRelease = 2

	managerConnections = 9  // INetworkListManager.GetNetworkConnections
	connectionsNext    = 8  // IEnumNetworkConnections.Next
	connectionNetwork  = 7  // INetworkConnection.GetNetwork
	connectionAdapter  = 12 // INetworkConnection.GetAdapterId
	networkName        = 7  // INetwork.GetName
	networkID          = 11 // INetwork.GetNetworkId
	networkCategory    = 18 // INetwork.GetCategory
)

func (o *comObject) release() {
	syscall.SyscallN(o.methods[comRelease], uintptr(unsafe.Pointer(o)))
}

func networks() ([]Network, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := desktopInit.Call(0, 0) // COINIT_MULTITHREADED
	if int32(hr) >= 0 {
		defer desktopUninit.Call()
	} else if uint32(hr) != 0x80010106 { // RPC_E_CHANGED_MODE: this thread already has COM
		return nil, comError("CoInitializeEx", hr)
	}
	var manager *comObject
	hr, _, _ = desktopCreate.Call(uintptr(unsafe.Pointer(&networkClass)), 0, 0x17, // CLSCTX_ALL
		uintptr(unsafe.Pointer(&networkManager)), uintptr(unsafe.Pointer(&manager)))
	if int32(hr) < 0 || manager == nil {
		return nil, comError("NetworkListManager", hr)
	}
	defer manager.release()
	var connections *comObject
	hr, _, _ = syscall.SyscallN(manager.methods[managerConnections], uintptr(unsafe.Pointer(manager)), uintptr(unsafe.Pointer(&connections)))
	if int32(hr) < 0 || connections == nil {
		return nil, comError("GetNetworkConnections", hr)
	}
	defer connections.release()
	var out []Network
	for range 256 {
		var c *comObject
		hr, _, _ = syscall.SyscallN(connections.methods[connectionsNext], uintptr(unsafe.Pointer(connections)), 1, uintptr(unsafe.Pointer(&c)), 0)
		if int32(hr) < 0 {
			return nil, comError("Next", hr)
		}
		if c == nil {
			break
		}
		if n, ok := networkOf(c); ok {
			out = append(out, n)
		}
		c.release()
	}
	return out, nil
}

// networkOf reads one connection. false: it is gone meanwhile, or Windows does not say everything about it.
func networkOf(c *comObject) (Network, bool) {
	var adapter, id syscall.GUID
	var n *comObject
	if hr, _, _ := syscall.SyscallN(c.methods[connectionAdapter], uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(&adapter))); int32(hr) < 0 {
		return Network{}, false
	}
	if hr, _, _ := syscall.SyscallN(c.methods[connectionNetwork], uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(&n))); int32(hr) < 0 || n == nil {
		return Network{}, false
	}
	defer n.release()
	if hr, _, _ := syscall.SyscallN(n.methods[networkID], uintptr(unsafe.Pointer(n)), uintptr(unsafe.Pointer(&id))); int32(hr) < 0 || id == (syscall.GUID{}) {
		return Network{}, false
	}
	category := int32(-1)
	if hr, _, _ := syscall.SyscallN(n.methods[networkCategory], uintptr(unsafe.Pointer(n)), uintptr(unsafe.Pointer(&category))); int32(hr) < 0 {
		return Network{}, false
	}
	const private, domain = 1, 2
	out := Network{Adapter: guidText(adapter), ID: guidText(id), Public: category != private && category != domain}
	var name *uint16
	if hr, _, _ := syscall.SyscallN(n.methods[networkName], uintptr(unsafe.Pointer(n)), uintptr(unsafe.Pointer(&name))); int32(hr) >= 0 && name != nil {
		out.Name = syscall.UTF16ToString(unsafe.Slice(name, bstrLen(name)))
		sysFreeString.Call(uintptr(unsafe.Pointer(name)))
	}
	return out, true
}

// bstrLen: a BSTR has its length in bytes in front of it.
func bstrLen(s *uint16) int { return int(*(*uint32)(unsafe.Add(unsafe.Pointer(s), -4)) / 2) }

func guidText(g syscall.GUID) string {
	return fmt.Sprintf("{%08X-%04X-%04X-%X-%X}", g.Data1, g.Data2, g.Data3, g.Data4[:2], g.Data4[2:])
}

func comError(what string, hr uintptr) error {
	return fmt.Errorf("network list: %s: HRESULT 0x%08x", what, uint32(hr))
}
