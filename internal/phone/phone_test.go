package phone

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/logx"
)

// ---- where it listens --------------------------------------------------------------------------------------------

func TestUsableAddresses(t *testing.T) {
	for _, tc := range []struct {
		name, desc string
		physical   bool
		addr       string
		want       string // name, network
	}{
		{"Wi-Fi", "Intel(R) Wi-Fi 6E AX211 160MHz", true, "192.168.1.20/24", "Wi-Fi 192.168.1.0/24"},
		{"Ethernet", "Realtek PCIe GbE Family Controller", true, "10.0.3.4/8", "Ethernet 10.0.0.0/8"},
		{"Ethernet", "Realtek PCIe GbE Family Controller", true, "172.31.0.9/16", "Ethernet 172.31.0.0/16"},
		{"public address", "Realtek PCIe GbE Family Controller", true, "203.0.113.5/24", ""},
		{"provider's NAT", "Realtek PCIe GbE Family Controller", true, "100.64.3.4/10", ""},
		{"no network", "Realtek PCIe GbE Family Controller", true, "169.254.7.8/16", ""},
		{"alone", "Realtek PCIe GbE Family Controller", true, "192.168.1.20/32", ""},
		{"vEthernet (WSL)", "Hyper-V Virtual Ethernet Adapter", false, "172.19.0.1/20", ""},
		{"VMware Network Adapter VMnet8", "VMware Virtual Ethernet Adapter for VMnet8", true, "192.168.80.1/24", ""},
		{"Some VPN", "WireGuard Tunnel", false, "10.8.0.2/24", ""},
		{"Loopback", "Software Loopback Interface 1", false, "127.0.0.1/8", ""},
		{"just outside 172.16/12", "Realtek PCIe GbE Family Controller", true, "172.32.0.9/16", ""},
	} {
		got := ""
		for _, a := range usable([]Adapter{{Name: tc.name, Description: tc.desc, Physical: tc.physical, Addresses: prefixes(tc.addr), Net: trusted("x")}}, nil).addresses {
			got += fmt.Sprintf("%s %s", a.Name, a.Network)
		}
		if got != tc.want {
			t.Errorf("%s (%s) %s: %q, want %q", tc.name, tc.desc, tc.addr, got, tc.want)
		}
	}
}

// 手机访问 is for the LAN only: the adapters of programs that join computers in different places to one network are never
// listened on, whatever they are called, whatever address they have, and also when there is nothing else.
func TestLANOnly(t *testing.T) {
	for _, app := range []struct{ name, desc, usual string }{
		{"Tailscale", "Tailscale Tunnel", "100.101.102.103/32"},
		{"ZeroTier One [8056c2e21c000001]", "ZeroTier Virtual Port", "28.1.2.3/7"},
		{"et_10_abc", "et_10_abc Tunnel", "100.64.3.4/10"},
		{"EasyTier", "EasyTier Tunnel", "10.144.144.3/24"},
	} {
		for _, name := range []string{app.name, "Ethernet", "Wi-Fi", "vEthernet (LAN)"} {
			for _, addr := range []string{app.usual, "10.147.17.5/24", "192.168.1.20/24", "172.20.0.5/16", "100.101.102.103/10"} {
				for _, net := range []*Network{nil, trusted("x"), {ID: "x", Public: true}} {
					a := Adapter{Name: name, Description: app.desc, MAC: "d8:5e:d3:01:02:03", Addresses: prefixes(addr), Net: net,
						Gateway: netip.MustParseAddr("10.0.0.1")}
					around := usable([]Adapter{a}, []string{placeOf(a, a.Addresses[0].Masked())})
					if len(around.addresses) != 0 || len(around.networks) != 0 || around.problem() != "offline" {
						t.Errorf("%s as %q, %s: %+v, %q", app.name, name, addr, around, around.problem())
					}
				}
			}
		}

		f := newFixture(t).on()
		lan := home()[0]
		a := Adapter{Name: "Ethernet 2", Description: app.desc, Addresses: prefixes("10.147.17.5/24", app.usual), Net: trusted("x")}
		f.move(lan, a) // beside the LAN: nobody gets in from there
		if got := f.net.hosts(); !slices.Equal(got, []string{lanHost}) || len(f.s.View().Addresses) != 1 {
			t.Fatalf("%s: listens on %v", app.name, got)
		}
		for _, from := range []string{"100.99.98.97", "100.64.0.1", "100.127.255.254", "10.147.17.9", "10.144.144.9", "28.1.2.4", "10.147.17.5"} {
			if res, err := f.phone(from).send("GET", "/", ""); err == nil {
				res.Body.Close()
				t.Errorf("%s: a connection from %s got in", app.name, from)
			}
		}
		f.move(a) // and alone
		if v := f.s.View(); len(f.net.hosts()) != 0 || v.Listening || v.Error != "offline" || len(v.Networks) != 0 {
			t.Fatalf("%s: %v %+v", app.name, f.net.hosts(), v)
		}
	}
}

func TestOffUntilSwitchedOn(t *testing.T) {
	f := newFixture(t)
	if got := f.net.hosts(); len(got) != 0 || f.s.On() {
		t.Fatalf("listens without being asked: %v", got)
	}
	if v := f.s.View(); v.Enabled || v.Listening || v.Port != DefaultPort || len(v.Addresses) != 0 || v.Pairing != nil {
		t.Fatalf("%+v", v)
	}
	yes := true
	if err := f.s.Pairing(&yes, true); err != nil || f.s.View().Pairing != nil {
		t.Fatalf("codes while it is off: %v %+v", err, f.s.View())
	}
	if _, err := os.Stat(f.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file nobody asked for: %v", err)
	}

	f.on()
	if got, want := f.net.hosts(), []string{lanHost}; !slices.Equal(got, want) {
		t.Fatalf("listens on %v, want %v", got, want)
	}
	v := f.s.View()
	want := []AddressView{{Name: "Ethernet", URL: "http://" + lanHost}}
	if !v.Listening || v.Error != "" || !slices.Equal(v.Addresses, want) {
		t.Fatalf("%+v", v)
	}
	no := false
	if err := f.s.Set(&no, nil); err != nil || len(f.net.hosts()) != 0 || f.s.On() {
		t.Fatalf("still on: %v %v", err, f.net.hosts())
	}
}

func TestFollowsTheNetwork(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")

	f.move(Adapter{Name: "Wi-Fi", Description: "Intel Wi-Fi", Physical: true, Addresses: prefixes("192.168.7.9/24"), Net: trusted("work")})
	if got := f.net.hosts(); !slices.Equal(got, []string{"192.168.7.9:20080"}) {
		t.Fatalf("listens on %v", got)
	}
	ev.want("bye", `{"why":"off"}`)
	h.host = "192.168.7.9:20080"
	if _, err := h.send("GET", "/", ""); err == nil {
		t.Fatal("a phone of the old network got in")
	}
	moved := f.phone("192.168.7.50")
	moved.host, moved.cookie = h.host, h.cookie
	moved.want(200, "", "GET", "/r/state", "")

	f.move()
	if v := f.s.View(); v.Listening || v.Error != "offline" || !v.Enabled {
		t.Fatalf("%+v", v)
	}
}

// cafe is a Wi-Fi of others, at the very address the computer has at home.
func cafe(id string) Adapter {
	return Adapter{Name: "Wi-Fi", Description: "Intel Wi-Fi", Physical: true, Addresses: prefixes("192.168.1.20/24"), Gateway: netip.MustParseAddr("192.168.1.1"),
		Net: &Network{ID: id, Name: "Free Wi-Fi", Public: true}}
}

// In a public network it does not listen until the user has chosen that network, and no other one.
func TestPublicNetwork(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")

	f.move(cafe("cafe"))
	ev.want("bye", `{"why":"off"}`)
	v := f.s.View()
	if len(f.net.hosts()) != 0 || v.Listening || !v.Enabled || v.Error != "public_network" || len(v.Networks) != 1 {
		t.Fatalf("%v %+v", f.net.hosts(), v)
	}
	here := v.Networks[0]
	if here.State != "public" || here.Name != "Free Wi-Fi" || here.Adapter != "Wi-Fi" || !placeForm.MatchString(here.ID) {
		t.Fatalf("%+v", here)
	}

	for _, bad := range []string{"", "cafe", strings.Repeat("0", 16), here.ID + "0"} {
		if err := f.s.ChooseNetwork(bad, true); err == nil || len(f.net.hosts()) != 0 {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if err := f.s.ChooseNetwork(here.ID, true); err != nil {
		t.Fatal(err)
	}
	v = f.s.View()
	if !v.Listening || v.Error != "" || len(v.Networks) != 1 || v.Networks[0].State != "allowed" || v.Networks[0].ID != here.ID {
		t.Fatalf("%+v", v)
	}
	h.want(200, "", "GET", "/r/state", "")
	if strings.Contains(f.file(), "cafe") || strings.Contains(f.file(), "Free") {
		t.Fatalf("where the user has been is in the file: %s", f.file())
	}

	// another one has to be chosen by itself, also when it looks the same but for what Windows knows it by
	f.move(cafe("station"))
	if v := f.s.View(); v.Listening || v.Error != "public_network" || v.Networks[0].ID == here.ID {
		t.Fatalf("%+v", v)
	}
	if err := f.s.ChooseNetwork(here.ID, true); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("chosen from elsewhere: %v", err)
	}
	elsewhere := cafe("cafe")
	elsewhere.Addresses = prefixes("10.0.0.7/24")
	f.move(elsewhere)
	if v := f.s.View(); v.Listening || v.Error != "public_network" {
		t.Fatalf("the same ID, other addresses: %+v", v)
	}

	// back in the first, after a restart of the manager too, it is remembered; and it can be taken back
	f.s.Close()
	f.mu.Lock()
	f.adapters = []Adapter{cafe("cafe")}
	f.mu.Unlock()
	f.open()
	if v := f.s.View(); !v.Listening || v.Networks[0].State != "allowed" {
		t.Fatalf("%+v", v)
	}
	if err := f.s.ChooseNetwork(here.ID, false); err != nil || len(f.net.hosts()) != 0 || f.s.View().Error != "public_network" {
		t.Fatalf("%v %+v", err, f.s.View())
	}
	f.move(home()...)
	if v := f.s.View(); !v.Listening || len(v.Networks) != 0 {
		t.Fatalf("%+v", v)
	}
	if clean := string(logx.StripPrivate([]byte(f.logged()), false)); strings.Contains(clean, "Free") || strings.Contains(clean, here.ID) {
		t.Errorf("%s", clean)
	}
}

func TestNetworkStates(t *testing.T) {
	lan := func(net *Network) Adapter {
		a := cafe("")
		a.Net = net
		return a
	}
	overlay := home()[1]
	noGateway := cafe("adhoc")
	noGateway.Gateway = netip.Addr{}
	for name, tc := range map[string]struct {
		adapters []Adapter
		listens  bool
		problem  string
		state    string // of the LAN; "" when there is nothing to say about it
	}{
		"private":                 {[]Adapter{lan(trusted("home"))}, true, "", ""},
		"public":                  {[]Adapter{cafe("x")}, false, "public_network", "public"},
		"Windows does not say":    {[]Adapter{lan(nil)}, false, "network_unknown", "unknown"},
		"one unknown, one public": {[]Adapter{lan(nil), cafe("x")}, false, "public_network", "unknown"},
		"public, and an overlay":  {[]Adapter{cafe("x"), overlay}, false, "public_network", "public"},
		"unknown, and an overlay": {[]Adapter{lan(nil), overlay}, false, "network_unknown", "unknown"},
		"nothing":                 {nil, false, "offline", ""},
	} {
		got := usable(tc.adapters, nil)
		state := ""
		if len(got.networks) > 0 {
			state = got.networks[0].State
		}
		if len(got.addresses) > 0 != tc.listens || got.problem() != tc.problem || state != tc.state {
			t.Errorf("%s: %+v, %q", name, got, got.problem())
		}
	}
	// a network that Windows could not tell from others later cannot be chosen
	if got := usable([]Adapter{noGateway}, []string{""}); len(got.addresses) != 0 || got.networks[0].ID != "" || got.networks[0].State != "public" {
		t.Errorf("%+v", got)
	}
}

// unsure is what a look finds while Windows does not say in time which networks these are.
func unsure(list ...Adapter) func() ([]Adapter, error) {
	list = slices.Clone(list)
	for k := range list {
		list[k].Net = nil
	}
	return func() ([]Adapter, error) { return slices.Clone(list), noNetworks{errors.New("the service is off")} }
}

// A late answer about the networks does not cut off the phones in a LAN where nothing else has changed, but only so often.
func TestNetworksReadLate(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")
	look := f.s.opt.Adapters
	open := []string{lanHost}
	for range 3 {
		f.s.opt.Adapters = unsure(home()...)
		for range blindMax - 1 {
			f.s.check()
			if v := f.s.View(); !slices.Equal(f.net.hosts(), open) || v.Error != "" || len(v.Networks) != 0 {
				t.Fatalf("%v %+v", f.net.hosts(), v)
			}
		}
		f.s.opt.Adapters = look
		f.s.check()
	}
	f.back.set(func() { f.back.list[0].State = "off" })
	f.s.Notify()
	ev.want("state", "") // the same connection as in the beginning

	// both kinds of failure count together
	f.s.opt.Adapters = func() ([]Adapter, error) { return nil, errors.New("no") }
	f.s.check()
	f.s.opt.Adapters = unsure(home()...)
	f.s.check()
	if !slices.Equal(f.net.hosts(), open) {
		t.Fatalf("%v", f.net.hosts())
	}
	f.s.check()
	if v := f.s.View(); len(f.net.hosts()) != 0 || v.Error != "network_unknown" || len(v.Networks) != 1 || v.Networks[0].State != "unknown" {
		t.Fatalf("%v %+v", f.net.hosts(), v)
	}
	ev.want("bye", `{"why":"off"}`)
	f.s.opt.Adapters = look
	f.s.check()
	if !slices.Equal(f.net.hosts(), open) {
		t.Fatalf("%v", f.net.hosts())
	}
}

// Only what is as it was is kept: anything new is an unknown network from the first look on.
func TestNetworksReadLateElsewhere(t *testing.T) {
	for name, change := range map[string]func(*Adapter){
		"address": func(a *Adapter) { a.Addresses = prefixes("192.168.1.21/24") },
		"network": func(a *Adapter) { a.Addresses = prefixes("192.168.1.20/16") },
		"more":    func(a *Adapter) { a.Addresses = prefixes("192.168.1.20/24", "10.0.0.5/24") },
		"gateway": func(a *Adapter) { a.Gateway = netip.MustParseAddr("192.168.1.254") },
		"none":    func(a *Adapter) { a.Gateway = netip.Addr{} },
		"card":    func(a *Adapter) { a.Name = "Wi-Fi" },
		"model":   func(a *Adapter) { a.Description = "Intel Wi-Fi" },
		"MAC":     func(a *Adapter) { a.MAC = "02:00:00:00:00:01" },
	} {
		f := newFixture(t).on()
		list := home()
		change(&list[0])
		f.s.opt.Adapters = unsure(list...)
		f.s.check()
		if v := f.s.View(); len(f.net.hosts()) != 0 || v.Error != "network_unknown" || len(v.Networks) == 0 || v.Networks[0].State != "unknown" {
			t.Errorf("%s: %v %+v", name, f.net.hosts(), v)
		}
	}

	// a port is kept, none is opened
	f := newFixture(t).on()
	f.s.opt.Adapters = unsure(home()...)
	port := DefaultPort + 1
	if err := f.s.Set(nil, &port); err != nil {
		t.Fatal(err)
	}
	if v := f.s.View(); len(f.net.hosts()) != 0 || len(v.Networks) != 1 || v.Networks[0].State != "unknown" {
		t.Fatalf("%v %+v", f.net.hosts(), v)
	}
	// nor is anything known from before it was switched off
	no, yes := false, true
	f.s.Set(&no, nil)
	f.s.Set(&yes, nil)
	if len(f.net.hosts()) != 0 {
		t.Fatalf("%v", f.net.hosts())
	}

	// a public network is kept while it is allowed, and closed at once when that is taken back
	f = newFixture(t).on()
	f.move(cafe("cafe"))
	id := f.s.View().Networks[0].ID
	f.s.ChooseNetwork(id, true)
	f.s.opt.Adapters = unsure(cafe("cafe"))
	f.s.check()
	if v := f.s.View(); !v.Listening || v.Networks[0].State != "allowed" {
		t.Fatalf("%+v", v)
	}
	if err := f.s.ChooseNetwork(id, false); err != nil || len(f.net.hosts()) != 0 || f.s.View().Error != "public_network" {
		t.Fatalf("%v %+v", err, f.s.View())
	}
	if err := f.s.ChooseNetwork(id, true); errs.CodeOf(err) != errs.NotFound || len(f.net.hosts()) != 0 {
		t.Fatalf("allowed without knowing where it is: %v", err)
	}
}

// When the kind of the networks can never be read, no LAN is listened on, and the log says why.
func TestNetworksUnreadable(t *testing.T) {
	f := newFixture(t)
	f.s.opt.Adapters = unsure(home()...)
	f.on()
	if v := f.s.View(); len(f.net.hosts()) != 0 || v.Error != "network_unknown" || len(v.Networks) != 1 || v.Networks[0].State != "unknown" {
		t.Fatalf("%v %+v", f.net.hosts(), v)
	}
	if !strings.Contains(f.logged(), "the service is off") {
		t.Error("nothing in the log")
	}
}

// A network that is taken back is closed at once, also when the network cards cannot be read just then.
func TestTakenBackWithoutALook(t *testing.T) {
	f := newFixture(t).on()
	cable := Adapter{Name: "Ethernet", Description: "Realtek PCIe GbE Family Controller", Physical: true, Addresses: prefixes("10.0.0.20/24"), Net: trusted("office")}
	f.move(cafe("cafe"), cable) // two LANs: the other one is not touched
	id := f.s.View().Networks[0].ID
	if err := f.s.ChooseNetwork(id, true); err != nil || len(f.net.hosts()) != 2 {
		t.Fatalf("%v %v", err, f.net.hosts())
	}
	look := f.s.opt.Adapters
	f.s.opt.Adapters = func() ([]Adapter, error) { return nil, errors.New("no") }
	if err := f.s.ChooseNetwork(id, false); err != nil {
		t.Fatal(err)
	}
	if v := f.s.View(); !slices.Equal(f.net.hosts(), []string{"10.0.0.20:20080"}) || v.Error != "" || v.Networks[0].State != "public" {
		t.Fatalf("%v %+v", f.net.hosts(), v)
	}
	f.s.opt.Adapters = look
	f.s.check()
	if !slices.Equal(f.net.hosts(), []string{"10.0.0.20:20080"}) {
		t.Fatalf("%v", f.net.hosts())
	}

	f.move(cafe("cafe")) // and with nothing else to listen on
	f.s.ChooseNetwork(id, true)
	f.s.opt.Adapters = func() ([]Adapter, error) { return nil, errors.New("no") }
	f.s.ChooseNetwork(id, false)
	if v := f.s.View(); v.Listening || v.Error != "public_network" {
		t.Fatalf("%+v", v)
	}
}

// One failed look changes nothing; after three in a row no LAN is listened on until there is a good one.
func TestBlind(t *testing.T) {
	f := newFixture(t).on()
	look := f.s.opt.Adapters
	fail := func() ([]Adapter, error) { return nil, errors.New("no") }
	open := []string{lanHost}
	for range 3 { // failures that are not in a row do not add up
		f.s.opt.Adapters = fail
		for range blindMax - 1 {
			f.s.check()
		}
		if !slices.Equal(f.net.hosts(), open) {
			t.Fatalf("%v", f.net.hosts())
		}
		f.s.opt.Adapters = look
		f.s.check()
	}
	f.s.opt.Adapters = fail
	for range blindMax + 2 {
		f.s.check()
	}
	v := f.s.View()
	if len(f.net.hosts()) != 0 || v.Error != "network_unknown" || len(v.Networks) != 1 || v.Networks[0].State != "unknown" || v.Networks[0].Adapter != "Ethernet" {
		t.Fatalf("%v %+v", f.net.hosts(), v)
	}
	f.s.opt.Adapters = look
	f.s.check()
	if v := f.s.View(); !slices.Equal(f.net.hosts(), open) || len(v.Networks) != 0 {
		t.Fatalf("%v %+v", f.net.hosts(), v)
	}
}

// Switching off waits for nothing, not even for Windows to say what network this is.
func TestSwitchedOffDuringALook(t *testing.T) {
	f := newFixture(t).on()
	in, out := make(chan struct{}), make(chan struct{})
	f.s.opt.Adapters = func() ([]Adapter, error) { close(in); <-out; return home(), nil }
	done := make(chan struct{})
	go func() { f.s.check(); close(done) }()
	<-in
	no := false
	if err := f.s.Set(&no, nil); err != nil || len(f.net.hosts()) != 0 {
		t.Fatalf("%v %v", err, f.net.hosts())
	}
	close(out)
	<-done
	if len(f.net.hosts()) != 0 {
		t.Fatal("the look that was on its way has opened it again")
	}
}

func TestHyperVSwitch(t *testing.T) {
	const mac = "d8:5e:d3:01:02:03"
	card := Adapter{Name: "Ethernet", Description: "Realtek PCIe GbE Family Controller", Physical: true, MAC: mac}
	port := Adapter{Name: "vEthernet (LAN)", Description: "Hyper-V Virtual Ethernet Adapter #3", MAC: mac, Gateway: netip.MustParseAddr("192.168.1.1"),
		Addresses: prefixes("192.168.1.20/24"), Net: trusted("home")}
	inside := Adapter{Name: "vEthernet (WSL)", Description: "Hyper-V Virtual Ethernet Adapter", MAC: "00:15:5d:c5:5c:ba", Addresses: prefixes("172.19.0.1/20"), Net: trusted("x")}
	with := func(a Adapter, change func(*Adapter)) Adapter { change(&a); return a }
	for name, tc := range map[string]struct {
		adapters []Adapter
		want     string // the address, or the problem
	}{
		"external switch":                {[]Adapter{card, inside, port}, "192.168.1.20"},
		"external switch, public":        {[]Adapter{card, with(port, func(a *Adapter) { a.Net = &Network{ID: "x", Public: true} })}, "public_network"},
		"only inner switches":            {[]Adapter{inside}, "offline"},
		"another MAC address":            {[]Adapter{card, with(port, func(a *Adapter) { a.MAC = "00:15:5d:01:02:03" })}, "virtual_adapter"},
		"no MAC addresses":               {[]Adapter{with(card, func(a *Adapter) { a.MAC = "" }), with(port, func(a *Adapter) { a.MAC = "" })}, "virtual_adapter"},
		"the card is not taken":          {[]Adapter{with(card, func(a *Adapter) { a.Addresses = prefixes("169.254.1.1/16") }), port}, "virtual_adapter"},
		"no such card":                   {[]Adapter{port}, "virtual_adapter"},
		"the other one is no card":       {[]Adapter{with(card, func(a *Adapter) { a.Physical = false }), port}, "virtual_adapter"},
		"a bridge":                       {[]Adapter{card, with(port, func(a *Adapter) { a.Description = "MAC Bridge Miniport" })}, "virtual_adapter"},
		"a virtual one without a way on": {[]Adapter{card, with(port, func(a *Adapter) { a.MAC, a.Gateway = "", netip.Addr{} })}, "offline"},
	} {
		around := usable(tc.adapters, nil)
		got := around.problem()
		for _, a := range around.addresses {
			got += a.IP.String()
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestPort(t *testing.T) {
	f := newFixture(t)
	f.net.busy[DefaultPort], f.net.busy[DefaultPort+1] = true, true
	f.on()
	if v := f.s.View(); v.Listening || v.Error != "port_in_use" || v.SuggestPort != DefaultPort+2 {
		t.Fatalf("%+v", v)
	}
	for _, bad := range []int{0, -1, 80, 1023, 65536} {
		if err := f.s.Set(nil, &bad); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("port %d: %v", bad, err)
		}
	}
	good := DefaultPort + 2
	if err := f.s.Set(nil, &good); err != nil {
		t.Fatal(err)
	}
	if v := f.s.View(); !v.Listening || v.Error != "" || v.SuggestPort != 0 || v.Port != good {
		t.Fatalf("%+v", v)
	}
	if err := f.s.Set(nil, nil); errs.CodeOf(err) != errs.Usage {
		t.Fatalf("nothing to change: %v", err)
	}
}

func TestUnsupported(t *testing.T) {
	s, err := New(Options{Path: filepath.Join(t.TempDir(), "x.json"), Backend: &fakeBackend{}, Files: os.DirFS(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Close()
	yes := true
	if v := s.View(); v.Error != "unsupported" || v.Enabled {
		t.Fatalf("%+v", v)
	}
	for name, err := range map[string]error{"set": s.Set(&yes, nil), "pairing": s.Pairing(&yes, false), "refuse": s.RefuseRequest("x"),
		"control": s.SetControl("x", true), "network": s.ChooseNetwork("0123456789abcdef", true), "remove": s.Remove("x"), "disconnect": s.Disconnect("x"), "restore": s.Restore("x")} {
		if errs.CodeOf(err) != errs.Unsupported {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// ---- who may connect ---------------------------------------------------------------------------------------------

func TestOnlyNeighboursConnect(t *testing.T) {
	f := newFixture(t).on()
	for _, tc := range []struct {
		name, from, host string
		in               bool
	}{
		{"a phone in the LAN", phoneAddr, lanHost, true},
		{"this computer: a tunnel, or an Android instance", "192.168.1.20", lanHost, false},
		{"this computer by another address", "172.17.0.1", lanHost, false},
		{"loopback", "127.0.0.1", lanHost, false},
		{"mapped loopback", "::ffff:127.0.0.1", lanHost, false},
		{"the internet", "203.0.113.9", lanHost, false},
		{"another private network", "10.1.2.3", lanHost, false},
		{"a provider's network at the LAN address", "100.64.0.9", lanHost, false},
		{"a tailnet member", "100.99.98.97", vpnHost, false},
		{"a tailnet member at the LAN address", "100.99.98.97", lanHost, false},
		{"this computer in the tailnet", "100.101.102.103", vpnHost, false},
		{"the LAN at the tailnet address", phoneAddr, vpnHost, false},
		{"the internet at the tailnet address", "203.0.113.9", vpnHost, false},
	} {
		h := f.phone(tc.from)
		h.host = tc.host
		res, err := h.send("GET", "/", "")
		if err == nil {
			res.Body.Close()
		}
		if (err == nil) != tc.in {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if log := f.logged(); strings.Count(log, "拒绝了不是从同一网络来的连接") != 1 {
		t.Errorf("one line a minute, not one per connection:\n%s", log)
	}
}

// Every condition of admits by itself: usable gives no network where they overlap, but nothing may depend on that.
func TestAdmits(t *testing.T) {
	wide := Address{IP: netip.MustParseAddr("192.168.1.20"), Network: netip.MustParsePrefix("0.0.0.0/0")}
	home := wide
	home.Network = netip.MustParsePrefix("192.168.1.0/24")
	own := map[netip.Addr]bool{netip.MustParseAddr("192.168.1.20"): true, netip.MustParseAddr("192.168.1.21"): true} // cable and Wi-Fi
	for _, tc := range []struct {
		at   Address
		peer string
		want bool
	}{
		{home, "192.168.1.50", true}, {home, "::ffff:192.168.1.50", true}, {home, "192.168.1.21", false}, {home, "192.168.1.20", false},
		{home, "192.168.2.50", false}, {home, "::1", false}, {home, "fe80::1", false},
		{wide, "10.9.8.7", true}, {wide, "127.0.0.1", false}, {wide, "8.8.8.8", false}, {wide, "169.254.1.1", false}, {wide, "100.64.0.9", false}, {wide, "100.99.98.97", false}, {wide, "0.0.0.0", false},
	} {
		if got := tc.at.admits(netip.MustParseAddr(tc.peer), own); got != tc.want {
			t.Errorf("%s at %s: %v", tc.peer, tc.at.Network, got)
		}
	}
	if (home.admits(netip.Addr{}, own)) {
		t.Error("no address at all")
	}
}

func TestForwardedRequestsAreRefused(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	for _, name := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Forwarded", "X-Real-IP", "CF-Connecting-IP",
		"CF-Ray", "True-Client-IP", "X-Client-IP", "Via", "Tailscale-User-Login", "Tailscale-User-Name", "Tailscale-Headers-Info", "Tailscale-Funnel-Request",
		"Ngrok-Trace-Id"} {
		for _, path := range []string{"/", "/r/state"} {
			h.want(403, "forbidden", "GET", path, "", header(name, "192.168.1.50"))
		}
		h.want(403, "forbidden", "POST", "/r/hello", "", header(name, "x"))
	}
	if log := f.logged(); strings.Count(log, "拒绝了转发来的请求") != 1 {
		t.Errorf("%s", log)
	}
	h.want(200, "", "GET", "/r/state", "")
}

func TestHost(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	for _, host := range []string{"evil.example:20080", "192.168.1.20", "192.168.1.20:80", "192.168.1.20:20081", "localhost:20080", "127.0.0.1:20080",
		vpnHost, "[::ffff:192.168.1.20]:20080"} {
		for _, path := range []string{"/", "/p/js/app.js", "/r/state", "/r/events"} {
			h.want(403, "forbidden", "GET", path, "", func(r *http.Request) { r.Host = host })
		}
	}
}

func TestOrigin(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	posts := []string{"/r/hello", "/r/pair", "/r/instances/0/start", "/r/instances/0/stop", "/r/instances/0/cancel", "/r/instances/0/input"}
	for _, origin := range []string{"", "null", "http://evil.example", "http://192.168.1.20", "http://192.168.1.20:8080", "https://" + lanHost,
		"http://" + vpnHost, "http://" + lanHost + "/", "http://" + lanHost + ".evil.example"} {
		for _, path := range posts {
			h.want(403, "forbidden", "POST", path, `{}`, header("Origin", origin))
		}
		if origin != "" {
			h.want(403, "forbidden", "GET", "/r/events", "", header("Origin", origin))
			h.want(403, "forbidden", "GET", "/r/instances/0/screen", "", header("Origin", origin))
		}
	}
	// a GET of the page itself has no Origin; the pictures need the header only the page can send
	h.want(403, "forbidden", "GET", "/r/instances/0/screen", "", header("X-ModAVD", ""))
	h.want(403, "forbidden", "GET", "/r/instances/0/screen?take=1", "", header("X-ModAVD", "0"))
	h.events().want("state", "")
	if calls := f.back.called(); len(calls) != 0 {
		t.Fatalf("something was done: %v", calls)
	}
}

func TestHeaders(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	for _, path := range []string{"/", "/p/js/app.js", "/nothing", "/r/state", "/r/instances/0/thumb"} {
		got := h.do("GET", path, "").header
		for name, want := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
			"Cross-Origin-Resource-Policy": "same-origin", "Content-Security-Policy": csp, "Access-Control-Allow-Origin": ""} {
			if got.Get(name) != want {
				t.Errorf("%s: %s = %q", path, name, got.Get(name))
			}
		}
		cache := "no-store"
		if path == "/" || strings.HasPrefix(path, "/p/") {
			cache = "no-cache"
		}
		if got.Get("Cache-Control") != cache {
			t.Errorf("%s: Cache-Control %q", path, got.Get("Cache-Control"))
		}
	}
	if !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe") {
		t.Errorf("csp %q", csp)
	}
}

func TestNothingElseIsThere(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	for _, r := range []string{"GET /r", "GET /r/", "GET /r/devices", "GET /r/instances", "GET /r/instances/0", "DELETE /r/instances/0", "GET /r/hello", "GET /r/pair",
		"PUT /r/state", "POST /r/state", "HEAD /r/state", "OPTIONS /r/state", "POST /r/events", "POST /r/instances/0/thumb", "HEAD /r/instances/0/screen",
		"GET /r/instances/0/start", "GET /r/instances/0/input", "POST /r/instances/0/restart", "POST /r/instances/12/start", "POST /r/instances/x/start",
		"GET /index.html", "GET /js/app.js", "GET /p", "GET /p/", "GET /p/dev/mock.js", "GET /p/notes.md", "GET /p/../phone.go", "GET //r/state", "GET /r//state",
		"GET /r/instances/0%2Fthumb", "POST /", "TRACE /", "GET /dev/mock.js", "GET /favicon.ico"} {
		method, path, _ := strings.Cut(r, " ")
		got := h.do(method, path, "")
		if got.status != 404 || method != "HEAD" && got.Error.Code != "not_found" {
			t.Errorf("%s: %d %s", r, got.status, got.body)
		}
	}
	if calls := f.back.called(); len(calls) != 0 {
		t.Fatalf("something was done: %v", calls)
	}
	if got := h.do("GET", "/", ""); got.status != 200 || got.body != "<p>page" {
		t.Fatalf("%+v", got)
	}
	if got := h.do("GET", "/p/js/app.js", ""); got.status != 200 || got.header.Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatalf("%+v", got)
	}
}

func TestWithoutAKey(t *testing.T) {
	f := newFixture(t).on()
	paired, id := f.paired(phoneAddr)
	h := f.phone("192.168.1.51")
	name, key, _ := strings.Cut(paired.cookie, "=")
	hash := f.s.set.deviceByID(id).Hash
	for _, cookie := range []string{"", name + "=", name + "=x", name + "=" + hash, name + "=" + id, "modavd_ui_20080=" + key, "modavd_phone=" + key, name + "=" + key + "x",
		name + "=" + strings.Repeat("a", 4000)} {
		h.cookie = cookie
		for _, r := range []string{"GET /r/state", "GET /r/events", "GET /r/instances/0/thumb", "GET /r/instances/0/screen", "POST /r/instances/3/start",
			"POST /r/instances/0/stop", "POST /r/instances/0/cancel", "POST /r/instances/0/input"} {
			method, path, _ := strings.Cut(r, " ")
			h.want(401, "unpaired", method, path, "")
		}
	}
	if calls := f.back.called(); len(calls) != 0 {
		t.Fatalf("something was done: %v", calls)
	}
}

// Connections without a key are counted; those of paired phones cannot be pushed out by them.
func TestStrangersCannotTakeThePlaces(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")
	for n := range 3 * maxStrangers {
		c, err := f.net.dial(t.Context(), fmt.Sprintf("192.168.1.%d", 100+n%8), lanHost)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	strangers := func() (all int, each map[netip.Addr]int) {
		f.s.conns.mu.Lock()
		defer f.s.conns.mu.Unlock()
		each = map[netip.Addr]int{}
		for c := range f.s.conns.open {
			if c.device == "" {
				all++
				each[c.peer]++
			}
		}
		return all, each
	}
	eventually(t, "the limit holds", func() bool { all, _ := strangers(); return all <= maxStrangers })
	for n := range 2 * maxStrangersEach {
		c, err := f.net.dial(t.Context(), "192.168.1.200", lanHost)
		if err != nil {
			t.Fatal(n, err)
		}
		defer c.Close()
	}
	eventually(t, "the limit of one address holds", func() bool {
		_, each := strangers()
		return each[netip.MustParseAddr("192.168.1.200")] == maxStrangersEach
	})
	f.back.set(func() { f.back.list[0].State = "off" })
	f.s.Notify()
	ev.want("state", "")
	h.want(200, "", "GET", "/r/state", "")
}

// A paired phone has a limit too; its oldest connection goes first.
func TestConnectionsOfOnePhone(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	count := func() (n int) {
		f.s.conns.mu.Lock()
		defer f.s.conns.mu.Unlock()
		for c := range f.s.conns.open {
			if c.device == id {
				n++
			}
		}
		return n
	}
	for range 2 * maxOfPhone {
		more := f.phone(phoneAddr) // a connection of its own
		more.cookie = h.cookie
		more.want(200, "", "GET", "/r/state", "")
		if n := count(); n > maxOfPhone {
			t.Fatalf("%d connections", n)
		}
	}
	if n := count(); n != maxOfPhone {
		t.Fatalf("%d connections", n)
	}
}

// ---- pairing -----------------------------------------------------------------------------------------------------

func TestPairWithTheQRCode(t *testing.T) {
	f := newFixture(t).on()
	codes := f.openPage()
	if !regexp.MustCompile(`^\d{6}$`).MatchString(codes.Code) || len(codes.Secret) < 22 {
		t.Fatalf("%+v", codes)
	}
	h := f.phone(phoneAddr)
	got := h.pairWith(`{"secret":"` + codes.Secret + `"}`)
	if strings.TrimSpace(got.body) != `{"device":{"name":"23127PN0CC","control":true}}` {
		t.Fatalf("%s", got.body)
	}
	set := got.header.Get("Set-Cookie")
	for _, part := range []string{"HttpOnly", "SameSite=Strict", "Path=/", "Max-Age=2592000"} {
		if !strings.Contains(set, part) {
			t.Errorf("cookie without %s", part)
		}
	}
	state := h.want(200, "", "GET", "/r/state", "")
	if !strings.HasPrefix(state.body, `{"device":{"name":"23127PN0CC","control":true},"instances":[{"index":0,"title":"one","state":"on","portrait":false,"note":""}`) ||
		state.header.Get("Set-Cookie") == "" {
		t.Fatalf("%s", state.body)
	}
	// used: neither the long text nor the digits let a second phone in
	other := f.phone("192.168.1.51")
	other.want(403, "pair_over", "POST", "/r/pair", `{"secret":"`+codes.Secret+`"}`)
	other.want(403, "pair_over", "POST", "/r/pair", `{"code":"`+codes.Code+`"}`)
	if v := f.s.View(); v.Pairing != nil || len(v.Devices) != 1 {
		t.Fatalf("%+v", v)
	}
	if again := f.openPage(); again.Secret == codes.Secret {
		t.Fatal("the page shows the used codes again")
	}
}

func TestPairWithTheDigits(t *testing.T) {
	f := newFixture(t).on()
	codes := f.openPage()
	h := f.phone(phoneAddr)
	h.pairWith(`{"code":"` + codes.Code + `"}`)
	f.phone("192.168.1.51").want(403, "pair_over", "POST", "/r/pair", `{"secret":"`+codes.Secret+`"}`)
}

func wrong(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

// Five wrong tries end a set of codes, whoever makes them.
func TestFiveWrongDigits(t *testing.T) {
	f := newFixture(t).on()
	codes := f.openPage()
	bad := `{"code":"` + wrong(codes.Code) + `"}`
	for n, from := range []string{"192.168.1.51", "192.168.1.52", "192.168.1.53", "192.168.1.51"} {
		if got := f.phone(from).want(403, "pair_wrong", "POST", "/r/pair", bad); got.Error.Left != 4-n {
			t.Fatalf("try %d: %d left", n, got.Error.Left)
		}
	}
	f.phone("192.168.1.54").want(403, "pair_over", "POST", "/r/pair", bad)
	h := f.phone(phoneAddr)
	h.want(403, "pair_over", "POST", "/r/pair", `{"code":"`+codes.Code+`"}`)
	h.want(403, "pair_over", "POST", "/r/pair", `{"secret":"`+codes.Secret+`"}`)
	// the page being open does not give new ones, 换一组 does
	yes := true
	f.clock.add(20 * time.Second)
	f.s.Pairing(&yes, false)
	if v := f.s.View(); v.Pairing != nil {
		t.Fatalf("%+v", v.Pairing)
	}
	f.s.Pairing(nil, true)
	v := f.s.View()
	h.pairWith(`{"code":"` + v.Pairing.Code + `"}`)
}

func TestCodesRunOut(t *testing.T) {
	for name, end := range map[string]func(*fixture){
		"time": func(f *fixture) {
			yes := true
			for range 6 {
				f.clock.add(20 * time.Second)
				if f.s.pair.set.expires.After(f.clock.now()) {
					f.s.Pairing(&yes, false)
				}
			}
		},
		"renewed":          func(f *fixture) { f.s.Pairing(nil, true) },
		"page closed":      func(f *fixture) { no := false; f.s.Pairing(&no, false) },
		"page gone silent": func(f *fixture) { f.clock.add(openLife) },
		"switched off": func(f *fixture) {
			no, yes := false, true
			f.s.Set(&no, nil)
			f.s.Set(&yes, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t).on()
			codes := f.openPage()
			end(f)
			h := f.phone(phoneAddr)
			for _, body := range []string{`{"secret":"` + codes.Secret + `"}`, `{"code":"` + codes.Code + `"}`} {
				got := h.do("POST", "/r/pair", body)
				if got.status != 403 || !strings.HasPrefix(got.Error.Code, "pair_") {
					t.Fatalf("%s: %d %s", body, got.status, got.body)
				}
			}
			if len(f.s.View().Devices) != 0 {
				t.Fatal("a phone got in")
			}
		})
	}
}

func TestPairingIsClosed(t *testing.T) {
	f := newFixture(t).on()
	h := f.phone(phoneAddr)
	h.want(403, "pair_closed", "POST", "/r/pair", `{"code":"123456"}`)
	for _, body := range []string{"", `{}`, `{"code":""}`, `{"code":"1","secret":"2"}`, `{"code":123456}`, `{"pin":"1"}`, `[]`, `{"code":"1"}{}`, `not json`,
		`{"code":"` + strings.Repeat("1", maxBody) + `"}`, `{"code":"123456"}` + strings.Repeat(" ", maxBody)} {
		h.want(400, "bad_request", "POST", "/r/pair", body)
	}
	h.want(400, "bad_request", "POST", "/r/pair", `{"code":"123456"}`, header("Content-Type", "text/plain"))
}

// Many phones with the right code at the same moment: one gets in.
func TestOneCodeOnePhone(t *testing.T) {
	f := newFixture(t).on()
	codes := f.openPage()
	var wg sync.WaitGroup
	var mu sync.Mutex
	statuses := map[int]int{}
	for n := range 12 {
		wg.Go(func() {
			h := f.phone(fmt.Sprintf("192.168.1.%d", 60+n))
			body := `{"code":"` + codes.Code + `"}`
			if n%2 == 0 {
				body = `{"secret":"` + codes.Secret + `"}`
			}
			res, err := h.send("POST", "/r/pair", body)
			if err != nil {
				return
			}
			res.Body.Close()
			mu.Lock()
			statuses[res.StatusCode]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if statuses[200] != 1 || len(f.s.View().Devices) != 1 {
		t.Fatalf("%v, %d phones", statuses, len(f.s.View().Devices))
	}
}

func TestAPhoneAsks(t *testing.T) {
	f := newFixture(t).on()
	h := f.phone(phoneAddr)
	if got := h.want(200, "", "POST", "/r/hello", ""); strings.TrimSpace(got.body) != `{"wait_s":120}` {
		t.Fatalf("%s", got.body)
	}
	v := f.s.View()
	if v.Request == nil || v.Pairing != nil || len(v.Request.Code) != 6 {
		t.Fatalf("%+v", v)
	}
	// a second one waits with the first: one window on the computer
	f.clock.add(30 * time.Second)
	if got := f.phone("192.168.1.51").want(200, "", "POST", "/r/hello", ""); strings.TrimSpace(got.body) != `{"wait_s":90}` {
		t.Fatalf("%s", got.body)
	}
	if again := f.s.View(); again.Request.ID != v.Request.ID || again.Request.Code != v.Request.Code {
		t.Fatalf("%+v", again.Request)
	}
	h.want(403, "pair_wrong", "POST", "/r/pair", `{"code":"`+wrong(v.Request.Code)+`"}`)
	h.pairWith(`{"code":"` + v.Request.Code + `"}`)
	if v := f.s.View(); v.Request != nil || len(v.Devices) != 1 {
		t.Fatalf("%+v", v)
	}
}

func TestRequestRunsOut(t *testing.T) {
	f := newFixture(t).on()
	h := f.phone(phoneAddr)
	h.want(200, "", "POST", "/r/hello", "")
	code := f.s.View().Request.Code
	f.clock.add(requestLife)
	h.want(403, "pair_over", "POST", "/r/pair", `{"code":"`+code+`"}`)
	h.want(403, "pair_closed", "POST", "/r/pair", `{"code":"`+code+`"}`)
	if f.s.View().Request != nil {
		t.Fatal("the request is still there")
	}
}

func TestRequestRefused(t *testing.T) {
	f := newFixture(t).on()
	h := f.phone(phoneAddr)
	h.want(200, "", "POST", "/r/hello", "")
	r := f.s.View().Request
	if err := f.s.RefuseRequest("nothing"); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("%v", err)
	}
	if err := f.s.RefuseRequest(r.ID); err != nil {
		t.Fatal(err)
	}
	h.want(403, "refused", "POST", "/r/pair", `{"code":"`+r.Code+`"}`)
	h.want(429, "slow_down", "POST", "/r/hello", "")
	f.phone("192.168.1.51").want(429, "slow_down", "POST", "/r/hello", "")
	f.clock.add(refusedQuiet - time.Second)
	h.want(429, "slow_down", "POST", "/r/hello", "")
	f.clock.add(time.Second)
	h.want(200, "", "POST", "/r/hello", "")
	if f.s.View().Request.Code == r.Code {
		t.Fatal("the refused code again")
	}
}

func TestRequestsAreCounted(t *testing.T) {
	f := newFixture(t).on()
	for n := range requestMax {
		f.phone(fmt.Sprintf("192.168.1.%d", 60+n)).want(200, "", "POST", "/r/hello", "")
		f.s.mu.Lock()
		f.s.pair.req = nil // it went away
		f.s.mu.Unlock()
		f.clock.add(time.Second)
	}
	f.phone("192.168.1.90").want(429, "slow_down", "POST", "/r/hello", "")
	f.clock.add(requestSpan)
	f.phone("192.168.1.90").want(200, "", "POST", "/r/hello", "")
}

// Somebody who asks and guesses all day while nobody is at the computer gets a handful of tries, not thousands.
func TestGuessingWhileNobodyIsThere(t *testing.T) {
	f := newFixture(t).on()
	h := f.phone(phoneAddr)
	tries := 0
	for range 24 * 60 { // a day, once a minute
		if h.do("POST", "/r/hello", "").status == 200 {
			for {
				r := f.s.View().Request
				if r == nil {
					break
				}
				tries++
				if h.do("POST", "/r/pair", `{"code":"`+wrong(r.Code)+`"}`).Error.Code != "pair_wrong" {
					break
				}
			}
		}
		f.clock.add(time.Minute)
	}
	if tries > wrongMax {
		t.Fatalf("%d tries", tries)
	}
	h.want(403, "closed", "POST", "/r/hello", "")
	f.openPage() // somebody is at the computer
	h.want(200, "", "POST", "/r/hello", "")
}

// A page left open gets a new code every two minutes; that ends too.
func TestGuessingAtAnOpenPage(t *testing.T) {
	f := newFixture(t).on()
	h := f.phone(phoneAddr)
	yes := true
	tries := 0
	for range 24 * 60 * 3 {
		f.s.Pairing(&yes, false)
		if p := f.s.View().Pairing; p != nil && f.s.pair.set.left > 1 { // stays below five a code
			tries++
			h.do("POST", "/r/pair", `{"code":"`+wrong(p.Code)+`"}`)
		}
		f.clock.add(20 * time.Second)
	}
	if tries > wrongMax || f.s.View().Pairing != nil {
		t.Fatalf("%d tries, %+v", tries, f.s.View().Pairing)
	}
	f.s.Pairing(nil, true)
	if f.s.View().Pairing == nil {
		t.Fatal("no new code after 换一组")
	}
}

// The page's timer pauses while its window is minimized: that is not somebody opening the page.
func TestPausesDoNotForgiveWrongCodes(t *testing.T) {
	f := newFixture(t).on()
	h := f.phone(phoneAddr)
	yes, no := true, false
	tries := 0
	guess := func() bool {
		p := f.s.View().Pairing
		if p == nil {
			return false
		}
		h.do("POST", "/r/pair", `{"code":"`+wrong(p.Code)+`"}`)
		tries++
		return true
	}
	for range 100 {
		f.s.Pairing(&yes, false)
		for range 3 {
			guess()
		}
		f.clock.add(openLife + 5*time.Second)
	}
	if tries != wrongMax {
		t.Fatalf("%d tries", tries)
	}
	// neither does switching it off and on
	f.s.Set(&no, nil)
	f.s.Set(&yes, nil)
	if f.s.Pairing(&yes, false); f.s.View().Pairing != nil {
		t.Fatal("a new code")
	}
	// closing the page does, also while it is switched off
	f.s.Set(&no, nil)
	f.s.Pairing(&no, false)
	f.s.Set(&yes, nil)
	h = f.phone(phoneAddr) // its old connection still ends at the port that was closed
	if f.s.Pairing(&yes, false); !guess() {
		t.Fatal("no code after the page was opened again")
	}
	if f.s.pair.wrong != 1 {
		t.Fatalf("%d", f.s.pair.wrong)
	}
	// a pause gives another code, with the count going on
	before := f.s.View().Pairing.Code
	f.clock.add(openLife + time.Second)
	f.s.Pairing(&yes, false)
	if v := f.s.View(); v.Pairing == nil || v.Pairing.Code == before || f.s.pair.wrong != 1 {
		t.Fatalf("%+v, %d wrong", v.Pairing, f.s.pair.wrong)
	}
	h.pairWith(`{"code":"` + f.s.View().Pairing.Code + `"}`)
	if f.s.pair.wrong != 0 {
		t.Fatal("a phone got in")
	}
}

func TestTwentyPhones(t *testing.T) {
	f := newFixture(t).on()
	var last *handset
	for n := range maxDevices {
		last, _ = f.paired(fmt.Sprintf("192.168.1.%d", 60+n))
	}
	names := map[string]bool{}
	for _, d := range f.s.View().Devices {
		names[d.Name] = true
	}
	if len(names) != maxDevices {
		t.Fatalf("names %v", names)
	}
	codes := f.openPage()
	h := f.phone(phoneAddr)
	h.want(403, "pair_full", "POST", "/r/pair", `{"secret":"`+codes.Secret+`"}`)
	// a phone that is one of them may get a new key; its old one is worth nothing then
	old := last.cookie
	last.pairWith(`{"secret":"` + codes.Secret + `"}`)
	if len(f.s.View().Devices) != maxDevices || last.cookie == old {
		t.Fatalf("%d phones", len(f.s.View().Devices))
	}
	last.cookie = old
	last.want(401, "unpaired", "GET", "/r/state", "")
	f.s.Remove(f.s.View().Devices[0].ID)
	h.pairWith(`{"secret":"` + f.openPage().Secret + `"}`)
}

// ---- what a paired phone may do ----------------------------------------------------------------------------------

func TestViewOnly(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")
	if err := f.s.SetControl(id, false); err != nil {
		t.Fatal(err)
	}
	if name, data := ev.next(); name != "state" || !strings.Contains(data, `"control":false`) {
		t.Fatalf("%s %s", name, data)
	}
	for _, r := range [][2]string{{"start", ""}, {"stop", ""}, {"cancel", ""}, {"input", `{"type":"tap","x":0.5,"y":0.5}`}, {"input", `{"type":"text","text":"x"}`},
		{"input", `{"type":"key","key":"home"}`}, {"input", `{"type":"swipe","x":0,"y":0,"to_x":1,"to_y":1,"ms":100}`}} {
		h.want(403, "view_only", "POST", "/r/instances/0/"+r[0], r[1])
	}
	h.want(403, "view_only", "GET", "/r/instances/0/screen?take=1", "")
	if calls := f.back.called(); len(calls) != 0 {
		t.Fatalf("something was done: %v", calls)
	}
	h.want(200, "", "GET", "/r/state", "")
	h.do("GET", "/r/instances/0/thumb", "")
	h.screen("0/screen").want(kindSize, `{"h":720,"w":1280}`)
	if !strings.Contains(f.file(), `"control":false`) {
		t.Fatal("not saved")
	}
	f.s.SetControl(id, true)
	h.want(202, "", "POST", "/r/instances/0/stop", "")
	if err := f.s.SetControl("nobody", true); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("%v", err)
	}
}

func TestActions(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	for _, what := range []string{"start", "stop", "cancel"} {
		h.want(202, "", "POST", "/r/instances/3/"+what, "")
		h.want(202, "", "POST", "/r/instances/3/"+what, "{}")
		for _, body := range []string{`{"force":true}`, `{"cancel_create":true}`, `{"headless":false}`, `{"launch":"com.x"}`, `{"grace":false}`} {
			h.want(400, "bad_request", "POST", "/r/instances/3/"+what, body)
		}
	}
	if got, want := f.back.called(), []string{"start 3", "start 3", "stop 3", "stop 3", "cancel 3", "cancel 3"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	f.back.err = Refuse(409, "blocked")
	h.want(409, "blocked", "POST", "/r/instances/3/start", "")
	f.back.err = errors.New(`C:\Users\<user>\secret path`)
	if got := h.want(500, "internal", "POST", "/r/instances/3/start", ""); strings.Contains(got.body, "secret") {
		t.Fatalf("%s", got.body)
	}
}

func TestInput(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	const path = "/r/instances/0/input"
	step := func() { f.clock.add(time.Second) }
	for body, want := range map[string]string{
		`{"type":"tap","x":0.5,"y":1}`:                                                            "tap 0 0.5 1",
		`{"type":"swipe","x":0,"y":0.25,"to_x":1,"to_y":0.75,"ms":200}`:                           "swipe 0 0 0.25 1 0.75 200",
		`{"type":"swipe","x":0.5,"y":0.5,"to_x":0.5,"to_y":0.5,"ms":999999}`:                      "swipe 0 0.5 0.5 0.5 0.5 5000",
		`{"type":"key","key":"recents"}`:                                                          "key 0 recents",
		`{"type":"typing","ops":[{"key":"backspace","times":3},{"text":"a"},{"key":"enter"}]}`:    "typing 0 [{ 0 backspace 3} {a 0  0} { 0 enter 0}]",
		`{"type":"touch","layout":"x","fingers":[{"id":7,"x":0,"y":1},{"id":8,"x":0.5,"y":0.5}]}`: "touch 0 true [{7 0 1} {8 0.5 0.5}]",
		`{"type":"touch","fingers":[]}`:                                                           "touch 0 true []",
		`{"type":"typing_end"}`:                                                                   "typing_end 0",
		`{"type":"text","text":"你好 😀\n"}`:                                                         "text 0 你好 😀\n",
	} {
		h.want(200, "", "POST", path, body)
		calls := f.back.called()
		if got := calls[len(calls)-1]; got != want {
			t.Errorf("%s: %q, want %q", body, got, want)
		}
		step()
	}
	before := len(f.back.called())
	for _, body := range []string{"", `{}`, `{"type":"tap"}`, `{"type":"tap","x":0.5}`, `{"type":"tap","x":-0.1,"y":0}`, `{"type":"tap","x":1.01,"y":0}`,
		`{"type":"tap","x":1e999,"y":0}`, `{"type":"tap","x":NaN,"y":0}`, `{"type":"tap","x":"0.5","y":0}`, `{"type":"swipe","x":0,"y":0,"to_x":1,"to_y":2,"ms":10}`,
		`{"type":"swipe","x":0,"y":0,"to_x":1,"to_y":1}`, `{"type":"swipe","x":0,"y":0,"to_x":1,"to_y":1,"ms":-5}`, `{"type":"swipe","x":0,"y":0,"ms":5}`,
		`{"type":"key","key":"power"}`, `{"type":"key","key":"KEYCODE_HOME; reboot"}`, `{"type":"key"}`, `{"type":"shell","text":"id"}`, `{"type":"typing"}`, `{"type":"touch","fingers":[{"id":1,"x":1.1,"y":0}]}`, `{"type":"touch","fingers":[{"id":1,"x":0,"y":0},{"id":1,"x":0,"y":0}]}`, `{"type":"touch","fingers":[{"id":1},{"id":2},{"id":3},{"id":4},{"id":5},{"id":6}]}`, `{"type":"typing","ops":[]}`, `{"type":"typing","ops":[{"key":"power"}]}`, `{"type":"typing","ops":[{"text":"\u001b"}]}`, `{"type":"text","text":""}`,
		`{"type":"text","text":"a\u0000b"}`, `{"type":"text","text":"\u001b[31m"}`, `{"type":"text","text":"` + strings.Repeat("字", 2001) + `"}`} {
		h.want(400, "bad_request", "POST", path, body)
		step()
	}
	if len(f.back.called()) != before {
		t.Fatalf("something was done: %v", f.back.called()[before:])
	}
	h.want(200, "", "POST", path, `{"type":"text","text":"`+strings.Repeat("字", 2000)+`"}`)
	for _, code := range []string{"no_field", "ime_window", "ime_unavailable"} {
		f.back.err = Refuse(409, code)
		h.want(409, code, "POST", path, `{"type":"text","text":"x"}`)
	}
}

func TestTwentyInputsASecond(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	other, _ := f.paired("192.168.1.51")
	const path, tap = "/r/instances/0/input", `{"type":"tap","x":0.5,"y":0.5}`
	for range inputRate {
		h.want(200, "", "POST", path, tap)
	}
	h.want(429, "slow_down", "POST", path, tap)
	h.want(429, "slow_down", "POST", "/r/instances/3/start", "")
	other.want(200, "", "POST", path, tap) // every phone for itself
	f.clock.add(100 * time.Millisecond)
	h.want(200, "", "POST", path, tap)
	h.want(200, "", "POST", path, tap)
	h.want(429, "slow_down", "POST", path, tap)
	// and not more than a few at the same time
	f.clock.add(time.Minute)
	for range inputQueue {
		if no := f.s.allow(id, false); no != nil {
			t.Fatal(no)
		}
	}
	h.want(429, "slow_down", "POST", path, tap)
	f.s.release(id)
	h.want(200, "", "POST", path, tap)
}

// Ten instances twice at once, then twenty a second: a phone cannot keep the computer busy with pictures.
func TestTwentyThumbsASecond(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	const path = "/r/instances/0/thumb?edge="
	for n := range thumbRate {
		h.want(200, "", "GET", fmt.Sprint(path, 100+n), "")
	}
	h.want(429, "slow_down", "GET", path+"90", "")
	h.want(200, "", "POST", "/r/instances/0/input", `{"type":"tap","x":0,"y":0}`) // counted apart
	f.clock.add(50 * time.Millisecond)
	h.want(200, "", "GET", path+"90", "")
	h.want(429, "slow_down", "GET", path+"90", "")
}

// A stream that is refused or given up at once cannot be asked for again and again either.
func TestFiveStreamsASecond(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	f.s.SetControl(id, false)
	f.back.set(func() { f.back.broken = Refuse(404, "not_found") })
	for range screenRate {
		h.want(404, "not_found", "GET", "/r/instances/9/screen", "")
	}
	h.want(429, "slow_down", "GET", "/r/instances/9/screen", "")
	h.want(200, "", "GET", "/r/state", "")
	f.clock.add(time.Second / screenRate)
	h.want(404, "not_found", "GET", "/r/instances/9/screen", "")
	h.want(429, "slow_down", "GET", "/r/instances/9/screen", "")
}

// Shutting down and taking it back, again and again, is one line each a minute.
func TestActionsDoNotFillTheLog(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	for range 50 {
		h.want(202, "", "POST", "/r/instances/0/stop", "")
		h.want(202, "", "POST", "/r/instances/0/cancel", "")
		f.clock.add(200 * time.Millisecond)
	}
	if log := f.logged(); strings.Count(log, "实例 0 stop") != 1 || strings.Count(log, "实例 0 cancel") != 1 {
		t.Fatalf("%s", log)
	}
	f.clock.add(time.Minute)
	h.want(202, "", "POST", "/r/instances/0/stop", "")
	if log := f.logged(); strings.Count(log, "实例 0 stop") != 2 {
		t.Fatalf("%s", log)
	}
}

// slowBody is the body of a request that is still on its way until more is closed.
type slowBody struct {
	started, more chan struct{}
	rest          *strings.Reader
	once          sync.Once
}

func (b *slowBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.started); <-b.more })
	return b.rest.Read(p)
}

// What is taken away while a request comes in is taken away for that one too.
func TestTakenAwayMeanwhile(t *testing.T) {
	for name, tc := range map[string]struct {
		take func(*Server, string)
		want int
	}{
		"view only": {func(s *Server, id string) { s.SetControl(id, false) }, 403},
		"removed":   {func(s *Server, id string) { s.Remove(id) }, 401},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t).on()
			h, id := f.paired(phoneAddr)
			body := &slowBody{started: make(chan struct{}), more: make(chan struct{}), rest: strings.NewReader(`{"type":"key","key":"home"}`)}
			got := make(chan int, 1)
			go func() {
				res, err := h.send("POST", "/r/instances/0/input", "{}", func(r *http.Request) { r.Body, r.ContentLength = io.NopCloser(body), -1 })
				if err != nil {
					got <- 0
					return
				}
				res.Body.Close()
				got <- res.StatusCode
			}()
			<-body.started
			eventually(t, "the request is let in", func() bool {
				f.s.conns.mu.Lock()
				defer f.s.conns.mu.Unlock()
				for c := range f.s.conns.open {
					if c.device == id {
						return true
					}
				}
				return false
			})
			time.Sleep(20 * time.Millisecond)
			tc.take(f.s, id)
			close(body.more)
			if status := <-got; status != tc.want {
				t.Errorf("%d", status)
			}
			if calls := f.back.called(); len(calls) != 0 {
				t.Fatalf("something was done: %v", calls)
			}
		})
	}
}

// ---- pictures ----------------------------------------------------------------------------------------------------

func TestPictures(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	p := h.screen("0/screen?edge=99999&fps=500&q=100")
	p.want(kindSize, `{"h":720,"w":1280}`)
	p.want(kindFrame, "picture 1")
	if u := f.s.View().Devices[0].Using; u == nil || *u != 0 || f.s.View().Devices[0].ID != id {
		t.Fatalf("%+v", f.s.View().Devices[0])
	}
	// the same picture is not sent again, another one is, and its size only when that is new
	f.back.set(func() { f.back.frame = Frame{JPEG: []byte("picture 2"), Width: 1280, Height: 720, ID: "2"} })
	p.want(kindFrame, "picture 2")
	f.back.set(func() { f.back.frame = Frame{JPEG: []byte("picture 3"), Width: 720, Height: 1280, ID: "3"} })
	p.want(kindSize, `{"h":1280,"w":720}`)
	p.want(kindFrame, "picture 3")
	f.back.mu.Lock()
	if f.back.asked[0] != "0 1600 85" {
		t.Errorf("the limits: %s", f.back.asked[0])
	}
	f.back.mu.Unlock()
	f.back.set(func() { f.back.broken = Refuse(409, "off") })
	p.over("off")
	eventually(t, "nobody looks", func() bool { return f.s.View().Devices[0].Using == nil })

	h.want(409, "off", "GET", "/r/instances/0/screen", "")
	f.back.set(func() { f.back.broken = nil })
	for _, query := range []string{"?edge=x", "?edge=0", "?fps=-1", "?q=1.5", "?take=yes"} {
		h.want(400, "bad_request", "GET", "/r/instances/0/screen"+query, "")
	}
	h.do("GET", "/r/instances/0/thumb?edge=4000", "")
	if calls := f.back.called(); !slices.Equal(calls, []string{"thumb 0 1024"}) {
		t.Fatalf("%v", calls)
	}
}

func TestOnePhonePerInstanceTwoInAll(t *testing.T) {
	f := newFixture(t).on()
	a, _ := f.paired("192.168.1.51")
	b, _ := f.paired("192.168.1.52")
	c, _ := f.paired("192.168.1.53")
	first := a.screen("0/screen")
	first.want(kindSize, `{"h":720,"w":1280}`)
	first.want(kindFrame, "picture 1")
	b.want(409, "taken", "GET", "/r/instances/0/screen", "")
	b.want(409, "taken", "POST", "/r/instances/0/input", `{"type":"tap","x":0,"y":0}`)
	a.want(200, "", "POST", "/r/instances/0/input", `{"type":"tap","x":0,"y":0}`)

	second := b.screen("3/screen")
	second.want(kindSize, `{"h":720,"w":1280}`)
	second.want(kindFrame, "picture 1")
	c.want(429, "too_many", "GET", "/r/instances/7/screen", "")
	c.want(409, "taken", "GET", "/r/instances/0/screen", "")

	third := c.screen("0/screen?take=1") // instead of a, so still two
	first.over("taken")
	third.want(kindSize, `{"h":720,"w":1280}`)
	a.want(409, "taken", "POST", "/r/instances/0/input", `{"type":"tap","x":0,"y":0}`)
	a.want(429, "too_many", "GET", "/r/instances/7/screen", "")

	again := b.screen("7/screen") // b looks at another one: its first stream ends
	second.over("taken")
	again.want(kindSize, `{"h":720,"w":1280}`)
}

// 断开连接 at the computer: the picture ends and does not come back by itself; the phone stays paired and may ask again.
func TestDisconnect(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")
	p := h.screen("0/screen")
	p.want(kindSize, `{"h":720,"w":1280}`)
	p.want(kindFrame, "picture 1")
	if v := f.s.View(); v.Devices[0].Using == nil || *v.Devices[0].Using != 0 {
		t.Fatalf("%+v", v.Devices)
	}
	if err := f.s.Disconnect(id); err != nil {
		t.Fatal(err)
	}
	p.over("taken")
	if v := f.s.View(); len(v.Devices) != 1 || v.Devices[0].Using != nil {
		t.Fatalf("%+v", v.Devices)
	}
	h.want(200, "", "GET", "/r/state", "")
	h.screen("0/screen?take=1").want(kindSize, `{"h":720,"w":1280}`)
	if err := f.s.Disconnect("x"); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("%v", err)
	}
}

// ---- being cut off -----------------------------------------------------------------------------------------------

func TestRemovedAtOnce(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")
	p := h.screen("0/screen")
	p.want(kindSize, `{"h":720,"w":1280}`)
	p.want(kindFrame, "picture 1")
	h.want(200, "", "GET", "/r/state", "") // a third connection, which stays open
	if err := f.s.Remove(id); err != nil {
		t.Fatal(err)
	}
	p.over("removed")
	ev.want("bye", `{"why":"removed"}`)
	if name, _ := ev.next(); name != "" {
		t.Fatalf("after the end: %s", name)
	}
	if strings.Contains(f.file(), id) || len(f.s.View().Devices) != 0 {
		t.Fatal("still on the disk")
	}
	eventually(t, "its connections are closed", func() bool {
		f.s.conns.mu.Lock()
		defer f.s.conns.mu.Unlock()
		for c := range f.s.conns.open {
			if c.device == id {
				return false
			}
		}
		return true
	})
	h.want(401, "unpaired", "GET", "/r/state", "")
	h.want(401, "unpaired", "POST", "/r/instances/0/start", "")
	if err := f.s.Remove(id); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("%v", err)
	}

	f.clock.add(undoTime - time.Second)
	if err := f.s.Restore(id); err != nil {
		t.Fatal(err)
	}
	h.want(200, "", "GET", "/r/state", "")
	f.s.Remove(id)
	f.clock.add(undoTime)
	if err := f.s.Restore(id); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("%v", err)
	}
	h.want(401, "unpaired", "GET", "/r/state", "")
}

// A phone that takes nothing any more cannot keep its stream open by that.
func TestRemovedWhileNotReading(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	f.back.set(func() { f.back.frame.JPEG = make([]byte, 1<<20) })
	h.screen("0/screen") // nothing is read
	if err := f.s.Remove(id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the stream ends", func() bool { return !f.s.Watching() })
}

func TestSwitchedOffAtOnce(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")
	p := h.screen("0/screen")
	p.want(kindSize, `{"h":720,"w":1280}`)
	p.want(kindFrame, "picture 1")
	no := false
	f.s.Set(&no, nil)
	p.over("lost")
	ev.want("bye", `{"why":"off"}`)
	if _, err := h.send("GET", "/r/state", ""); err == nil {
		t.Fatal("still there")
	}
	f.on()
	h.want(200, "", "GET", "/r/state", "") // still paired
}

func TestCloseEndsIt(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	ev := h.events()
	ev.want("state", "")
	go f.s.Close() // it waits a moment for the phones to take the goodbye
	ev.want("bye", `{"why":"off"}`)
	eventually(t, "it is closed", func() bool { return !f.s.On() })
	if len(f.net.hosts()) != 0 {
		t.Fatal("still open")
	}
	f.s.Close()
}

func TestThirtyDays(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	f.clock.add(deviceIdle - time.Hour)
	h.want(200, "", "GET", "/r/state", "") // used: another thirty days
	f.clock.add(deviceIdle - time.Hour)
	h.want(200, "", "GET", "/r/state", "")
	res, err := h.send("GET", "/r/events", "") // a page that only listens keeps its cookie as well
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if c := res.Cookies(); len(c) != 1 || c[0].MaxAge != int(deviceIdle/time.Second) || c[0].Name+"="+c[0].Value != h.cookie {
		t.Fatalf("%v", c)
	}
	ev := h.events()
	ev.want("state", "")
	f.clock.add(deviceIdle)
	h.want(401, "unpaired", "GET", "/r/state", "")
	f.s.check()
	ev.want("bye", `{"why":"expired"}`)
	if len(f.s.View().Devices) != 0 || strings.Contains(f.file(), "23127PN0CC") {
		t.Fatal("still paired")
	}
}

// ---- the file and the log ----------------------------------------------------------------------------------------

func TestTheFileKeepsNoKey(t *testing.T) {
	f := newFixture(t).on()
	h, id := f.paired(phoneAddr)
	name, key, _ := strings.Cut(h.cookie, "=")
	text := f.file()
	if strings.Contains(text, key) || !strings.Contains(text, hashKey(key)) || !strings.Contains(text, id) {
		t.Fatalf("%s", text)
	}
	// a new manager knows the phone and is on again
	f.s.Close()
	f.open()
	if !f.s.On() || f.s.cookieName() != name {
		t.Fatal("not as it was")
	}
	h.want(200, "", "GET", "/r/state", "")
	port := 20090
	f.s.Set(nil, &port)
	h.host = "192.168.1.20:20090"
	h.want(200, "", "GET", "/r/state", "") // another port is the same phone
}

func TestBrokenFile(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	f.s.Close()
	good := f.file()
	edit := func(change func(map[string]any)) string {
		var v map[string]any
		json.Unmarshal([]byte(good), &v)
		change(v)
		out, _ := json.Marshal(v)
		return string(out)
	}
	phone := func(v map[string]any) map[string]any { return v["devices"].([]any)[0].(map[string]any) }
	for name, text := range map[string]string{
		"empty":           "",
		"cut":             good[:len(good)/2],
		"not JSON":        "\x00\x00\x00",
		"another version": edit(func(v map[string]any) { v["v"] = 2 }),
		"unknown field":   edit(func(v map[string]any) { v["public"] = true }),
		"port":            edit(func(v map[string]any) { v["port"] = 80 }),
		"cookie":          edit(func(v map[string]any) { v["cookie"] = "a; b" }),
		"network":         edit(func(v map[string]any) { v["networks"] = []string{"home"} }),
		"networks":        edit(func(v map[string]any) { v["networks"] = slices.Repeat([]string{"0123456789abcdef"}, maxNetworks+1) }),
		"empty hash":      edit(func(v map[string]any) { phone(v)["key"] = "" }),
		"name":            edit(func(v map[string]any) { phone(v)["name"] = "a\nb" }),
		"twice":           edit(func(v map[string]any) { v["devices"] = append(v["devices"].([]any), phone(v)) }),
		"too large":       good + strings.Repeat(" ", maxFile),
	} {
		if err := os.WriteFile(f.path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		f.open()
		if v := f.s.View(); v.Enabled || v.Listening || len(v.Devices) != 0 || v.Port != DefaultPort {
			t.Errorf("%s: %+v", name, v)
		}
		f.s.Close()
	}
	if !strings.Contains(f.logged(), "无法读取手机访问设置，本次不启用手机访问，也不使用已有配对") {
		t.Error("nothing in the log")
	}
	// a clock that was years ahead does not make a phone live for years
	os.WriteFile(f.path, []byte(edit(func(v map[string]any) { phone(v)["seen"] = "2036-01-01T00:00:00Z" })), 0o600)
	f.open()
	if len(f.s.View().Devices) != 1 {
		t.Fatal("the phone is gone")
	}
	f.clock.add(deviceIdle)
	h.want(401, "unpaired", "GET", "/r/state", "")
}

func TestNotSavedNotGiven(t *testing.T) {
	f := newFixture(t).on()
	_, id := f.paired(phoneAddr)
	f.s.SetControl(id, false)
	codes := f.openPage()
	good := f.path
	f.s.opt.Path = filepath.Join(good, "not a folder", "x.json")
	h := f.phone("192.168.1.51")
	h.want(500, "internal", "POST", "/r/pair", `{"secret":"`+codes.Secret+`"}`)
	if err := f.s.SetControl(id, true); err == nil || f.s.View().Devices[0].Control || len(f.s.View().Devices) != 1 {
		t.Fatalf("%v %+v", err, f.s.View().Devices)
	}
	f.move(cafe("cafe"))
	if err := f.s.ChooseNetwork(f.s.View().Networks[0].ID, true); err == nil || f.s.View().Listening {
		t.Fatalf("%v", err)
	}
	f.move(home()...)
	port := 20099
	if err := f.s.Set(nil, &port); err == nil || f.s.View().Port != DefaultPort {
		t.Fatalf("%v", err)
	}
	// switching off and taking away work at once and reach the disk later
	no := false
	if err := f.s.Set(&no, nil); err == nil || f.s.On() || len(f.net.hosts()) != 0 {
		t.Fatalf("%v, on %v", err, f.net.hosts())
	}
	if err := f.s.Remove(id); err == nil || len(f.s.View().Devices) != 0 {
		t.Fatalf("%v", err)
	}
	f.s.opt.Path = good
	f.s.check()
	if text := f.file(); strings.Contains(text, id) || !strings.Contains(text, `"enabled":false`) {
		t.Fatal("still in the file")
	}
}

func TestTheLogSaysNoSecrets(t *testing.T) {
	f := newFixture(t).on()
	codes := f.openPage()
	h := f.phone(phoneAddr)
	bad := wrong(codes.Code)
	h.want(403, "pair_wrong", "POST", "/r/pair", `{"code":"`+bad+`"}`)
	h.want(403, "pair_over", "POST", "/r/pair", `{"secret":"guess-guess-guess"}`)
	h.pairWith(`{"secret":"` + codes.Secret + `"}`)
	h.want(200, "", "POST", "/r/instances/0/input", `{"type":"text","text":"my password"}`)
	h.want(202, "", "POST", "/r/instances/0/start", "")
	f.phone("203.0.113.9").send("GET", "/", "")
	// The connection is closed before the line is written.
	eventually(t, "the refused connection is in the log", func() bool { return strings.Contains(f.logged(), "拒绝了不是从同一网络来的连接") })
	id := f.s.View().Devices[0].ID
	f.s.Remove(id)
	log := f.logged()
	_, key, _ := strings.Cut(h.cookie, "=")
	for _, secret := range []string{codes.Code, codes.Secret, bad, "guess-guess-guess", key, hashKey(key), "my password"} {
		if strings.Contains(log, secret) {
			t.Errorf("the log has %q", secret)
		}
	}
	for _, line := range []string{"配对码不正确", "配对成功", "移除了一台手机", "拒绝了不是从同一网络来的连接"} {
		if strings.Count(log, line) != 1 {
			t.Errorf("%s: %d lines", line, strings.Count(log, line))
		}
	}
	if !strings.Contains(log, "23127PN0CC") || !strings.Contains(log, phoneAddr) {
		t.Error("the user cannot see which phone it was")
	}
	clean := string(logx.StripPrivate([]byte(log), false))
	for _, private := range []string{"23127PN0CC", "192.168.", "203.0.113", "100.101", "Ethernet"} {
		if strings.Contains(clean, private) {
			t.Errorf("a problem report would have %q:\n%s", private, clean)
		}
	}
}

func TestNames(t *testing.T) {
	for agent, want := range map[string]string{
		"Mozilla/5.0 (Linux; Android 14; 23127PN0CC Build/UKQ1.230804.001; wv) AppleWebKit/537.36": "23127PN0CC",
		"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 Chrome/159.0.0.0 Mobile":            "Android",
		"Mozilla/5.0 (Linux; U; Android 14; zh-cn; Mi 14 Build/X) AppleWebKit/537.36":              "Mi 14",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_6 like Mac OS X) AppleWebKit/605.1.15":              "iPhone",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36":                             "Windows",
		"": "Browser",
		"Mozilla/5.0 (Linux; Android 14; a\x1b[31m〕<b>\u202e" + strings.Repeat("x", 90) + ") AppleWebKit": "a31mb" + strings.Repeat("x", maxName-5),
	} {
		if got := nameOf(agent); got != want {
			t.Errorf("%q: %q, want %q", agent, got, want)
		}
	}
}
