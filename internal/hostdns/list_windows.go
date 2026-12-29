package hostdns

import (
	"errors"
	"net/netip"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

// list reads the DNS servers of the adapters that are up.
func list() ([]Server, error) {
	const flags = windows.GAA_FLAG_SKIP_UNICAST | windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST
	size := uint32(32 << 10)
	var buf []byte
	for try := 0; ; try++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if errors.Is(err, windows.ERROR_NO_DATA) {
			return nil, nil
		}
		if !errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) || try == 3 {
			return nil, err
		}
	}
	var out []Server
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		if a.OperStatus != windows.IfOperStatusUp {
			continue
		}
		for d := a.FirstDnsServerAddress; d != nil; d = d.Next {
			addr, ok := netip.AddrFromSlice(d.Address.IP())
			if !ok {
				continue
			}
			s := Server{Addr: addr.Unmap(), Adapter: windows.UTF16PtrToString(a.Description), metric: a.Ipv4Metric}
			if s.Addr.Is6() {
				s.metric = a.Ipv6Metric
				if s.Addr.IsLinkLocalUnicast() {
					s.Addr = s.Addr.WithZone(strconv.FormatUint(uint64(a.Ipv6IfIndex), 10))
				}
			}
			out = append(out, s)
		}
	}
	return ordered(out), nil
}
