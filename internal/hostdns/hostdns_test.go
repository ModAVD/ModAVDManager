package hostdns

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func servers(addrs ...string) []Server {
	var out []Server
	for _, a := range addrs {
		out = append(out, Server{Addr: netip.MustParseAddr(a)})
	}
	return out
}

// fake answers after the given time; an address that is not there stays silent until the probe gives up.
func fake(after map[string]time.Duration) probeFunc {
	return func(ctx context.Context, a netip.Addr) bool {
		d, ok := after[a.String()]
		if !ok {
			d = probeTimeout
		}
		select {
		case <-time.After(d):
			return ok
		case <-ctx.Done():
			return false
		}
	}
}

func TestChoose(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name   string
		system []Server
		after  map[string]time.Duration
		source Source
		arg    string
		atMost time.Duration
	}{
		{"all answer", servers("192.168.1.1", "10.0.0.1"), map[string]time.Duration{"192.168.1.1": 5 * ms, "10.0.0.1": 9 * ms}, Default, "", 9 * ms},
		{"first is dead", servers("10.9.9.9", "192.168.1.1"), map[string]time.Duration{"192.168.1.1": 5 * ms}, System, "192.168.1.1", probeTimeout},
		{"a dead one further down costs little", servers("192.168.1.1", "10.9.9.9"), map[string]time.Duration{"192.168.1.1": 5 * ms}, System, "192.168.1.1", settle + 5*ms},
		{"a slow first server is waited for", servers("10.8.0.1", "192.168.1.1"), map[string]time.Duration{"10.8.0.1": 700 * ms, "192.168.1.1": 5 * ms}, Default, "", 700 * ms},
		{"link-local is out of the engine's reach", servers("fe80::1%7", "192.168.1.1"), map[string]time.Duration{"fe80::1%7": ms, "192.168.1.1": 5 * ms}, System, "192.168.1.1", 5*ms + settle},
		{"only link-local", servers("fe80::1%7"), map[string]time.Duration{"fe80::1%7": ms, "8.8.8.8": 20 * ms, "1.1.1.1": 30 * ms}, Public, "8.8.8.8", 20 * ms},
		{"none answers, fastest public one", servers("10.9.9.9"), map[string]time.Duration{"8.8.8.8": 20 * ms, "223.5.5.5": 8 * ms}, Public, "223.5.5.5", probeTimeout + 8*ms},
		{"no servers at all", nil, map[string]time.Duration{"1.1.1.1": 8 * ms}, Public, "1.1.1.1", 8 * ms},
		{"nothing answers anywhere", servers("10.9.9.9"), nil, Default, "", 2 * probeTimeout},
		{"no more than the engine takes", servers("10.9.9.9", "10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5"),
			map[string]time.Duration{"10.0.0.1": ms, "10.0.0.2": ms, "10.0.0.3": ms, "10.0.0.4": ms, "10.0.0.5": ms}, System, "10.0.0.1,10.0.0.2,10.0.0.3,10.0.0.4", probeTimeout + settle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				p := choose(t.Context(), tc.system, fake(tc.after))
				if p.Source != tc.source || p.Arg() != tc.arg {
					t.Errorf("source %v, servers %q; want %v, %q", p.Source, p.Arg(), tc.source, tc.arg)
				}
				if took := time.Since(start); took > tc.atMost {
					t.Errorf("took %v, want at most %v", took, tc.atMost)
				}
			})
		})
	}
}

func TestAskAllWaitsForEveryServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := askAll(t.Context(), servers("192.168.1.1", "10.0.0.1"),
			fake(map[string]time.Duration{"192.168.1.1": time.Millisecond, "10.0.0.1": 900 * time.Millisecond}), true)
		if !got[0].OK || !got[1].OK {
			t.Errorf("got %+v", got)
		}
	})
}

func TestChooseCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		start := time.Now()
		if p := choose(ctx, servers("192.168.1.1"), fake(nil)); p.Source != Default || p.Arg() != "" || time.Since(start) != 0 {
			t.Errorf("got %+v after %v", p, time.Since(start))
		}
	})
}

func TestOrdered(t *testing.T) {
	in := servers("0.0.0.0", "fec0:0:0:ffff::1%3", "192.168.1.1", "10.8.0.1", "192.168.1.1", "fe80::1%3", "fe80::1%4")
	for k, m := range []uint32{1, 1, 35, 5, 50, 35, 40} {
		in[k].metric = m
	}
	var got []string
	for _, s := range ordered(in) {
		got = append(got, s.Addr.String())
	}
	if want := []string{"10.8.0.1", "192.168.1.1", "fe80::1%3", "fe80::1%4"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseList(t *testing.T) {
	for in, want := range map[string]string{
		"8.8.8.8":                         "8.8.8.8",
		" 8.8.8.8 , 1.1.1.1,8.8.8.8":      "8.8.8.8,1.1.1.1",
		"2001:4860:4860:0::8888":          "2001:4860:4860::8888",
		"127.0.0.1":                       "127.0.0.1",
		"1.1.1.1,1.1.1.2,1.1.1.3,1.1.1.4": "1.1.1.1,1.1.1.2,1.1.1.3,1.1.1.4",
	} {
		if got, ok := ParseList(in); !ok || got != want {
			t.Errorf("ParseList(%q) = %q, %t; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", ",", "8.8.8.8,", "dns.google", "8.8.8.8:53", "0.0.0.0", "224.0.0.1", "fe80::1", "fe80::1%3",
		"8.8.8.8 -qemu", "1.1.1.1,1.1.1.2,1.1.1.3,1.1.1.4,1.1.1.5"} {
		if got, ok := ParseList(in); ok {
			t.Errorf("ParseList(%q) = %q, want it refused", in, got)
		}
	}
}

// dnsServer answers every question on 127.0.0.1 with rcode and no records; the first drop questions get no answer.
func dnsServer(t *testing.T, rcode byte, drop int) netip.AddrPort {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 1500)
		for n := 0; ; n++ {
			size, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < drop {
				continue
			}
			buf[2] |= 0x80                // a response
			buf[3] = 0x80 | rcode&0x0f    // recursion available
			buf[10], buf[11] = 0, 0       // no additional records
			q := buf[:min(size, 12+19+4)] // the header and the question for www.microsoft.com
			_, _ = c.WriteTo(q, from)
		}
	}()
	return c.LocalAddr().(*net.UDPAddr).AddrPort()
}

func TestProbe(t *testing.T) {
	const noError, servFail, nxDomain, refused = 0, 2, 3, 5
	for _, tc := range []struct {
		name  string
		rcode byte
		drop  int
		want  bool
	}{
		{"answers", noError, 0, true},
		{"no such name", nxDomain, 0, true},
		{"first packet lost", noError, 1, true},
		{"server failure", servFail, 0, false},
		{"refused", refused, 0, false},
		{"silent", noError, 1000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			if got := probeAt(t.Context(), dnsServer(t, tc.rcode, tc.drop)); got != tc.want {
				t.Errorf("got %t, want %t", got, tc.want)
			}
			if took := time.Since(start); took > 5*probeTimeout {
				t.Errorf("took %v", took)
			}
		})
	}
}
