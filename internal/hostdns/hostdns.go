// Package hostdns checks which DNS servers of this computer answer, and picks the ones a new-engine instance is
// started with (ModAVD/ModAVD#1021).
//
// The new engine gives Android one DNS address, 10.0.2.3, and sends everything asked there to the first server of the
// computer's list. When that one does not answer, nothing is asked of the next: every name fails inside Android while
// the computer itself, which does try the others, is online. The engine also drops the interface a link-local IPv6
// server (fe80::…) belongs to, so it cannot reach such a server.
package hostdns

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// probeTimeout is how long a server gets to answer. A second question goes out after resendAfter, because one lost
	// UDP packet says nothing about the server.
	probeTimeout = time.Second
	resendAfter  = 300 * time.Millisecond
	// settle is how long the servers after the first working one still get. Android only ever uses the first, so a dead
	// server of some virtual adapter further down the list must not cost every start a full probeTimeout.
	settle = 200 * time.Millisecond
	// MaxServers is how many servers the engine takes.
	MaxServers = 4
	// probeName is an ordinary name that resolves everywhere. A server that says it does not exist works too.
	probeName = "www.microsoft.com."
)

// public are the servers asked when none of the computer's own answers: AliDNS, DNSPod, Google, Cloudflare. The first
// to answer is used, so they need no choice by region.
var public = []netip.Addr{
	netip.MustParseAddr("223.5.5.5"),
	netip.MustParseAddr("119.29.29.29"),
	netip.MustParseAddr("8.8.8.8"),
	netip.MustParseAddr("1.1.1.1"),
}

// Server is one DNS server of the computer.
type Server struct {
	Addr    netip.Addr // a link-local IPv6 address carries its interface as the zone
	Adapter string     // what the adapter is, in the words of its driver
	metric  uint32     // lower is preferred by Windows
}

// Usable says whether the engine can send to s at all.
func (s Server) Usable() bool { return !s.Addr.IsLinkLocalUnicast() || s.Addr.Is4() }

// Result is what asking one server gave.
type Result struct {
	Server
	OK bool
}

// Source is where the servers of a Plan come from.
type Source int

const (
	// Default: nothing is passed on, the engine reads the computer's list itself. Every server answered, or none did
	// and the public ones did not either.
	Default Source = iota
	// System: the computer's servers that answered
	System
	// Public: a public server, because none of the computer's answered
	Public
)

// Plan is what one start does about DNS.
type Plan struct {
	Source  Source
	Servers []netip.Addr // for the engine, best first; nil with Default
	System  []Result     // the computer's servers in Windows' order
}

// Healthy says whether every server of the computer answered.
func (p Plan) Healthy() bool {
	return len(p.System) > 0 && !slices.ContainsFunc(p.System, func(r Result) bool { return !r.OK })
}

// Arg is the servers as the engine's -dns-server takes them; "" when nothing is to be passed on.
func (p Plan) Arg() string { return Join(p.Servers) }

// Join writes addresses separated by commas.
func Join(addrs []netip.Addr) string {
	s := make([]string, len(addrs))
	for k, a := range addrs {
		s[k] = a.String()
	}
	return strings.Join(s, ",")
}

// ParseList reads 1 to MaxServers addresses separated by commas, and returns them as Join writes them. Addresses the
// engine cannot send to are refused.
func ParseList(v string) (string, bool) {
	var out []netip.Addr
	for part := range strings.SplitSeq(v, ",") {
		a, err := netip.ParseAddr(strings.TrimSpace(part))
		if err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() || !(Server{Addr: a}).Usable() {
			return "", false
		}
		if a = a.Unmap(); !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return Join(out), len(out) <= MaxServers
}

type probeFunc func(context.Context, netip.Addr) bool

// Choose reads the computer's servers, asks them and decides. err is only about reading the list.
func Choose(ctx context.Context) (Plan, error) {
	servers, err := list()
	if err != nil {
		return Plan{}, err
	}
	return choose(ctx, servers, probe), nil
}

func choose(ctx context.Context, servers []Server, ask probeFunc) Plan {
	p := Plan{System: askAll(ctx, servers, ask, false)}
	if p.Healthy() {
		return p
	}
	for _, r := range p.System {
		if r.OK && len(p.Servers) < MaxServers {
			p.Servers = append(p.Servers, r.Addr)
		}
	}
	if len(p.Servers) > 0 {
		p.Source = System
		return p
	}
	if a, ok := fastest(ctx, public, ask); ok {
		p.Source, p.Servers = Public, []netip.Addr{a}
	}
	return p
}

// Check asks every server of the computer and waits for each one, for the problem report.
func Check(ctx context.Context) ([]Result, error) {
	servers, err := list()
	if err != nil {
		return nil, err
	}
	return askAll(ctx, servers, probe, true), nil
}

// askAll asks all servers at once. Unless all is set it stops waiting settle after the best usable server that works
// is known; a server that has not answered by then counts as not working.
func askAll(ctx context.Context, servers []Server, ask probeFunc, all bool) []Result {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		index int
		ok    bool
	}
	results := make([]Result, len(servers))
	done := make([]bool, len(servers))
	answers := make(chan answer, len(servers))
	waiting := 0
	for k, s := range servers {
		results[k].Server = s
		if !s.Usable() {
			done[k] = true
			continue
		}
		waiting++
		go func() { answers <- answer{k, ask(ctx, s.Addr)} }()
	}
	var enough <-chan time.Time
	for ; waiting > 0; waiting-- {
		select {
		case a := <-answers:
			done[a.index], results[a.index].OK = true, a.ok
		case <-enough:
			return results
		}
		if !all && enough == nil && bestKnown(results, done) {
			enough = time.After(settle)
		}
	}
	return results
}

// bestKnown: a server works and every one before it is known not to.
func bestKnown(results []Result, done []bool) bool {
	for k := range results {
		if !done[k] {
			return false
		}
		if results[k].OK {
			return true
		}
	}
	return false
}

// fastest is the first of addrs to answer.
func fastest(ctx context.Context, addrs []netip.Addr, ask probeFunc) (netip.Addr, bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan netip.Addr, len(addrs))
	for _, a := range addrs {
		go func() {
			if !ask(ctx, a) {
				a = netip.Addr{}
			}
			answers <- a
		}()
	}
	for range addrs {
		if a := <-answers; a.IsValid() {
			return a, true
		}
	}
	return netip.Addr{}, false
}

// probe asks the server at addr for probeName. An address or "no such name" both show that it works; an error answer
// (SERVFAIL, REFUSED) or silence does not.
func probe(ctx context.Context, addr netip.Addr) bool {
	return probeAt(ctx, netip.AddrPortFrom(addr, 53))
}

func probeAt(ctx context.Context, server netip.AddrPort) bool {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	const tries = 2
	answers := make(chan bool, tries)
	for k := range tries {
		go func() {
			if k > 0 {
				select {
				case <-time.After(time.Duration(k) * resendAfter):
				case <-ctx.Done():
					answers <- false
					return
				}
			}
			answers <- askOnce(ctx, server)
		}()
	}
	for range tries {
		if <-answers {
			return true
		}
	}
	return false
}

func askOnce(ctx context.Context, server netip.AddrPort) bool {
	var dialed atomic.Bool
	r := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		dialed.Store(true)
		var d net.Dialer
		return d.DialContext(ctx, network, server.String())
	}}
	_, err := r.LookupNetIP(ctx, "ip4", probeName)
	if !dialed.Load() {
		return false // the hosts file answered, not the server
	}
	var de *net.DNSError
	return err == nil || errors.As(err, &de) && de.IsNotFound
}

// ordered puts the servers in the order Windows prefers them, each address once. Windows lists the site-local
// fec0:0:0:ffff::1 to ::3 for adapters without an IPv6 server; nothing is there, and the engine skips them as well.
func ordered(servers []Server) []Server {
	siteLocal := netip.MustParsePrefix("fec0::/10")
	servers = slices.DeleteFunc(servers, func(s Server) bool {
		return !s.Addr.IsValid() || s.Addr.IsUnspecified() || siteLocal.Contains(s.Addr.WithZone(""))
	})
	slices.SortStableFunc(servers, func(a, b Server) int { return cmp.Compare(a.metric, b.metric) })
	var out []Server
	for _, s := range servers {
		if !slices.ContainsFunc(out, func(o Server) bool { return o.Addr == s.Addr }) {
			out = append(out, s)
		}
	}
	return out
}
