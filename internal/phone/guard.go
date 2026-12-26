package phone

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// Adapter is one network adapter of this computer that is up, with its IPv4 addresses.
type Adapter struct {
	Name        string // as the user named it
	Description string // as its driver calls itself
	Physical    bool   // a real network card
	Addresses   []netip.Prefix
	MAC         string     // its hardware address, "" when it has none
	Gateway     netip.Addr // its IPv4 default gateway, the way to other networks; not valid when it has none
	Net         *Network   // what it is connected to; nil: Windows does not say, or not yet
}

// sameBut: b is a as before, whatever network they are said to be in.
func (a Adapter) sameBut(b Adapter) bool {
	return a.Name == b.Name && a.Description == b.Description && a.Physical == b.Physical && a.MAC == b.MAC && a.Gateway == b.Gateway &&
		slices.Equal(a.Addresses, b.Addresses)
}

// Network is what an adapter is connected to, as Windows knows it again (Windows' own list of networks).
type Network struct {
	ID     string
	Name   string
	Public bool // 公用: a network whose other members the user, or Windows by itself, does not trust
}

// Address is one the phones may use: the server listens on it, and only its own network may connect.
type Address struct {
	Name    string
	IP      netip.Addr
	Network netip.Prefix
	Place   string // placeOf the network: the same address in another network is another Address
}

// NetworkView is a LAN the user may have to do something about.
type NetworkView struct {
	ID      string `json:"id"`      // for POST /api/phone/network; "": it cannot be chosen, because it could not be told from others later
	Name    string `json:"name"`    // as Windows calls it
	Adapter string `json:"adapter"` // as the user named it
	State   string `json:"state"`   // public, allowed (public, but the user has chosen it) or unknown
}

const (
	netPublic  = "public"
	netAllowed = "allowed"
	netUnknown = "unknown"
)

// surroundings is what a look at the network cards found.
type surroundings struct {
	addresses []Address
	networks  []NetworkView
	virtual   bool // a switch, bridge or team that leads to other networks was left out: nothing says for certain what is behind it
}

// problem is why there is nothing to listen on.
func (s surroundings) problem() string {
	has := func(state string) bool {
		return slices.ContainsFunc(s.networks, func(n NetworkView) bool { return n.State == state })
	}
	switch {
	case len(s.addresses) > 0:
		return ""
	case has(netPublic):
		return "public_network"
	case has(netUnknown):
		return "network_unknown"
	case s.virtual:
		return "virtual_adapter"
	}
	return "offline"
}

// placeOf is a name for the network an adapter is in, to remember the user's choice by: Windows' ID of it together with
// its addresses. "" without a gateway: such networks have nothing Windows could know them by, and might share an ID.
func placeOf(a Adapter, network netip.Prefix) string {
	if a.Net == nil || a.Net.ID == "" || !a.Gateway.IsValid() {
		return ""
	}
	sum := sha256.Sum256([]byte(a.Net.ID + " " + network.String()))
	return hex.EncodeToString(sum[:8])
}

// isSwitchPort: a is this computer's own port at some Hyper-V switch.
func isSwitchPort(a Adapter) bool {
	return strings.HasPrefix(strings.ToLower(a.Description), "hyper-v virtual ethernet adapter")
}

// external: a is this computer's own port at an external Hyper-V switch. When such a switch takes a network card, the
// card loses its addresses to this adapter, which also gets the card's MAC address. The switches that are only inside the
// computer (Default Switch, WSL, internal and NAT ones) have made-up addresses (00-15-5D-…) that no card has.
func external(a Adapter, all []Adapter) bool {
	if a.Physical || a.MAC == "" || !isSwitchPort(a) {
		return false
	}
	return slices.ContainsFunc(all, func(card Adapter) bool { return card.Physical && card.MAC == a.MAC && len(card.Addresses) == 0 })
}

// joined: a stands for other adapters: a Hyper-V switch, a network bridge or a team of network cards.
func joined(a Adapter) bool {
	desc := strings.ToLower(a.Description)
	return isSwitchPort(a) || strings.HasPrefix(desc, "microsoft network adapter multiplexor") || strings.HasPrefix(desc, "mac bridge miniport")
}

// usable picks the addresses to listen on: the private ones (RFC 1918) of real network cards, and nothing else. 手机访问 is
// for the LAN only. Every virtual adapter is left out, whatever it is called and whatever address it has, also when there is
// no other: those of virtual machines, and those of programs that join computers in different places to one network.
//
// A LAN that Windows has as 公用 is left out as well, unless the user has chosen it (chosen has its place): the computer
// may have been carried into a café with 手机访问 still on. So is one Windows says nothing about, which it does for some
// seconds after connecting: it may be a public one.
func usable(adapters []Adapter, chosen []string) surroundings {
	var out surroundings
	for _, a := range adapters {
		card := a.Physical && !strings.Contains(strings.ToLower(a.Description), "virtual") || external(a, adapters)
		for _, p := range a.Addresses {
			ip := p.Addr()
			if !p.IsValid() || !ip.Is4() || !ip.IsPrivate() {
				continue
			}
			if !card {
				out.virtual = out.virtual || joined(a) && a.Gateway.IsValid()
				continue
			}
			found := Address{Name: a.Name, IP: ip, Network: p.Masked()}
			if found.Network.Bits() > 30 { // no network to tell the neighbours by
				continue
			}
			found.Place = placeOf(a, found.Network)
			view := NetworkView{ID: found.Place, Adapter: a.Name}
			switch {
			case a.Net == nil:
				view.State = netUnknown
			case !a.Net.Public:
			case found.Place != "" && slices.Contains(chosen, found.Place):
				view.State = netAllowed
			default:
				view.State = netPublic
			}
			if view.State != "" {
				if a.Net != nil {
					view.Name = a.Net.Name
				}
				if !slices.Contains(out.networks, view) {
					out.networks = append(out.networks, view)
				}
			}
			if view.State != netUnknown && view.State != netPublic {
				out.addresses = append(out.addresses, found)
			}
		}
	}
	seen := map[netip.Addr]bool{}
	out.addresses = slices.DeleteFunc(out.addresses, func(a Address) bool { again := seen[a.IP]; seen[a.IP] = true; return again })
	return out
}

// ownAddresses are all addresses of this computer. A tunnel program running here (frp, ngrok, a port proxy, and the
// Android instances themselves) reaches the port from one of them, never from a neighbour's.
func ownAddresses(adapters []Adapter) map[netip.Addr]bool {
	own := map[netip.Addr]bool{}
	for _, a := range adapters {
		for _, p := range a.Addresses {
			own[p.Addr()] = true
		}
	}
	return own
}

// admits: a connection from peer to this address is one of a neighbour in the same private network.
func (a Address) admits(peer netip.Addr, own map[netip.Addr]bool) bool {
	peer = peer.Unmap()
	return peer.Is4() && !peer.IsLoopback() && peer.IsPrivate() &&
		a.Network.Contains(peer) && peer != a.IP && !own[peer]
}

// forwarded: some program between the phone and here has passed the request on. Then the address it came from says
// nothing about who sent it.
func forwarded(h http.Header) bool {
	for name := range h {
		switch name = strings.ToLower(name); name {
		case "forwarded", "via", "x-real-ip", "x-client-ip", "x-cluster-client-ip", "true-client-ip", "x-original-host":
			return true
		}
		for _, prefix := range []string{"x-forwarded", "cf-", "ngrok-"} {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		}
		// what other tunnels say about who is at their far end; no browser sends any of these
		if strings.Contains(name, "-user-") || strings.HasSuffix(name, "-funnel-request") || strings.HasSuffix(name, "-headers-info") {
			return true
		}
	}
	return false
}

const (
	// Connections that have not shown a key: more push out the oldest one. The phones that are paired are not counted, so
	// nobody can take their place.
	maxStrangers     = 32
	maxStrangersEach = 8 // of one address
	// Connections of one paired phone. Its browser opens six at most; what is above is left over from a lost network.
	maxOfPhone = 16
)

// conn is a connection to the phone port. device is the paired phone it belongs to, "" until a request on it shows a key.
type conn struct {
	net.Conn
	list   *connList
	peer   netip.Addr
	born   int64
	device string // guarded by list.mu
	once   sync.Once
}

func (c *conn) Close() error {
	c.once.Do(func() { c.list.remove(c) })
	return c.Conn.Close()
}

type connList struct {
	mu   sync.Mutex
	seq  int64
	open map[*conn]bool
}

func newConnList() *connList { return &connList{open: map[*conn]bool{}} }

// add takes a new connection in and returns the one that has to go for it, if any.
func (l *connList) add(c net.Conn, peer netip.Addr) (*conn, *conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	added := &conn{Conn: c, list: l, peer: peer, born: l.seq}
	l.open[added] = true
	var all, same int
	var oldest, oldestSame *conn
	for o := range l.open {
		if o.device != "" {
			continue
		}
		all++
		if oldest == nil || o.born < oldest.born {
			oldest = o
		}
		if o.peer == peer {
			same++
			if oldestSame == nil || o.born < oldestSame.born {
				oldestSame = o
			}
		}
	}
	switch {
	case same > maxStrangersEach:
		return added, oldestSame
	case all > maxStrangers:
		return added, oldest
	}
	return added, nil
}

func (l *connList) remove(c *conn) {
	l.mu.Lock()
	delete(l.open, c)
	l.mu.Unlock()
}

// claim: a request on c showed the key of this phone. It returns the phone's connection that has to go for it, if any.
func (l *connList) claim(c *conn, device string) *conn {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c.device == device {
		return nil
	}
	c.device = device
	n := 0
	var oldest *conn
	for o := range l.open {
		if o.device == device && o != c {
			n++
			if oldest == nil || o.born < oldest.born {
				oldest = o
			}
		}
	}
	if n < maxOfPhone {
		return nil
	}
	return oldest
}

// closeOf ends every connection of a phone.
func (l *connList) closeOf(device string) {
	l.mu.Lock()
	var gone []*conn
	for c := range l.open {
		if c.device == device {
			gone = append(gone, c)
		}
	}
	l.mu.Unlock()
	for _, c := range gone {
		c.Close()
	}
}

// listener lets only neighbours in; the others are hung up on before a byte of theirs is read.
type listener struct {
	net.Listener
	admits  func(peer netip.Addr) bool
	refused func(peer netip.Addr)
	conns   *connList
}

func (l *listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		from, err := netip.ParseAddrPort(c.RemoteAddr().String())
		if err != nil || !l.admits(from.Addr()) {
			c.Close()
			l.refused(from.Addr())
			continue
		}
		added, old := l.conns.add(c, from.Addr().Unmap())
		if old != nil {
			old.Close()
		}
		return added, nil
	}
}

// bucket allows rate actions a second, and as many at once.
type bucket struct {
	rate float64
	have float64
	at   time.Time
}

func (b *bucket) take(now time.Time) bool {
	if b.at.IsZero() {
		b.have = b.rate
	} else if passed := now.Sub(b.at).Seconds(); passed > 0 {
		b.have = min(b.rate, b.have+passed*b.rate)
	}
	b.at = now
	if b.have < 1 {
		return false
	}
	b.have--
	return true
}
