package phone

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"modavd/internal/win"
)

// networksWait is for Windows' list of networks, which takes a few milliseconds.
const networksWait = 3 * time.Second

// adapters lists the network adapters that are up, with their IPv4 addresses.
func adapters() ([]Adapter, error) {
	networks, unsure := win.Networks(networksWait)
	out, err := adaptersIn(networks, 0)
	if err == nil && slices.ContainsFunc(out, func(a Adapter) bool { return !a.Physical && a.Gateway.IsValid() && isSwitchPort(a) }) {
		// The network card behind a Hyper-V switch is not one of TCP/IP's any more. Listing those as well takes several
		// times as long, so it is done only for this.
		out, err = adaptersIn(networks, windows.GAA_FLAG_INCLUDE_ALL_INTERFACES)
	}
	if err == nil && unsure != nil {
		err = noNetworks{unsure}
	}
	return out, err
}

func adaptersIn(networks []win.Network, more uint32) ([]Adapter, error) {
	flags := windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER | windows.GAA_FLAG_INCLUDE_GATEWAYS | more
	size := uint32(32 << 10)
	var buf []byte
	for try := 0; ; try++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_INET, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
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
	var out []Adapter
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		if a.OperStatus != windows.IfOperStatusUp {
			continue
		}
		found := Adapter{Name: windows.UTF16PtrToString(a.FriendlyName), Description: windows.UTF16PtrToString(a.Description),
			Physical: physical(a.IfIndex), Gateway: gatewayOf(a), Net: networkOf(windows.BytePtrToString(a.AdapterName), networks)}
		if mac := a.PhysicalAddress[:min(a.PhysicalAddressLength, uint32(len(a.PhysicalAddress)))]; len(mac) == 6 {
			found.MAC = net.HardwareAddr(mac).String()
		}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if ip, ok := netip.AddrFromSlice(u.Address.IP().To4()); ok && u.OnLinkPrefixLength <= 32 {
				found.Addresses = append(found.Addresses, netip.PrefixFrom(ip, int(u.OnLinkPrefixLength)))
			}
		}
		out = append(out, found)
	}
	return out, nil
}

func gatewayOf(a *windows.IpAdapterAddresses) netip.Addr {
	for g := a.FirstGatewayAddress; g != nil; g = g.Next {
		if ip, ok := netip.AddrFromSlice(g.Address.IP().To4()); ok && !ip.IsUnspecified() {
			return ip
		}
	}
	return netip.Addr{}
}

// networkOf is the network of the adapter with this GUID; a public one when there are several.
func networkOf(adapter string, all []win.Network) *Network {
	var found *Network
	for _, n := range all {
		if strings.EqualFold(n.Adapter, adapter) && (found == nil || n.Public) {
			found = &Network{ID: n.ID, Name: n.Name, Public: n.Public}
		}
	}
	return found
}

// physical: Windows says that there is hardware behind the adapter, and that it is for a cable or Wi-Fi (a modem is not:
// what is around it is no LAN). When it cannot say, there is none.
func physical(index uint32) bool {
	const hardwareInterface = 1 // MIB_IF_ROW2.InterfaceAndOperStatusFlags.HardwareInterface
	row := windows.MibIfRow2{InterfaceIndex: index}
	return windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row) == nil &&
		row.InterfaceAndOperStatusFlags&hardwareInterface != 0 &&
		(row.Type == windows.IF_TYPE_ETHERNET_CSMACD || row.Type == windows.IF_TYPE_IEEE80211)
}
