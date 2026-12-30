package phone

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"modavd/internal/logx"
	"modavd/internal/remotemodule"
	"modavd/internal/typing"
)

// The tests never open a port: the server listens in a network of its own, in memory, where a connection may come from
// any address. This computer is .20 there, a phone .50.
const (
	lanHost   = "192.168.1.20:20080"
	vpnHost   = "100.101.102.103:20080" // this computer in a tailnet, where it must not listen
	phoneAddr = "192.168.1.50"
)

type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

type memNet struct {
	mu   sync.Mutex
	open map[netip.AddrPort]*memListener
	busy map[int]bool // ports another program has
}

type memListener struct {
	net   *memNet
	addr  netip.AddrPort
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *memListener) Close() error {
	l.once.Do(func() {
		close(l.done)
		l.net.mu.Lock()
		delete(l.net.open, l.addr)
		l.net.mu.Unlock()
	})
	return nil
}

func (l *memListener) Addr() net.Addr { return net.TCPAddrFromAddrPort(l.addr) }

type memConn struct {
	net.Conn
	from, to netip.AddrPort
}

func (c memConn) RemoteAddr() net.Addr { return net.TCPAddrFromAddrPort(c.from) }
func (c memConn) LocalAddr() net.Addr  { return net.TCPAddrFromAddrPort(c.to) }

func (n *memNet) listen(a netip.AddrPort) (net.Listener, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.busy[int(a.Port())] || n.open[a] != nil {
		return nil, &net.OpError{Op: "listen", Err: syscall.EADDRINUSE}
	}
	l := &memListener{net: n, addr: a, conns: make(chan net.Conn), done: make(chan struct{})}
	n.open[a] = l
	return l, nil
}

func (n *memNet) dial(ctx context.Context, from, to string) (net.Conn, error) {
	at := netip.MustParseAddrPort(to)
	n.mu.Lock()
	l := n.open[at]
	n.mu.Unlock()
	if l == nil {
		return nil, errors.New("connection refused")
	}
	here, there := net.Pipe()
	select {
	case l.conns <- memConn{there, netip.AddrPortFrom(netip.MustParseAddr(from), 40000), at}:
		return here, nil
	case <-l.done:
		return nil, errors.New("connection refused")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (n *memNet) hosts() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := []string{}
	for a := range n.open {
		out = append(out, a.String())
	}
	slices.Sort(out)
	return out
}

type fakeBackend struct {
	mu     sync.Mutex
	calls  []string
	err    error // of every action
	list   []Instance
	frame  Frame
	broken error // of Frame
	asked  []string
}

func (b *fakeBackend) call(format string, args ...any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, fmt.Sprintf(format, args...))
	return b.err
}

func (b *fakeBackend) called() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

func (b *fakeBackend) set(f func()) { b.mu.Lock(); f(); b.mu.Unlock() }

func (b *fakeBackend) Instances(context.Context) ([]Instance, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.list), nil
}
func (b *fakeBackend) Start(_ context.Context, i int) error  { return b.call("start %d", i) }
func (b *fakeBackend) Stop(_ context.Context, i int) error   { return b.call("stop %d", i) }
func (b *fakeBackend) Cancel(_ context.Context, i int) error { return b.call("cancel %d", i) }
func (b *fakeBackend) Thumb(_ context.Context, i, edge int) (Frame, error) {
	return Frame{JPEG: []byte("thumb"), Width: edge, Height: 1, ID: "t"}, b.call("thumb %d %d", i, edge)
}
func (b *fakeBackend) Frame(_ context.Context, i, edge, quality int, after string) (Frame, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.asked) < 100 {
		b.asked = append(b.asked, fmt.Sprintf("%d %d %d", i, edge, quality))
	}
	if b.broken != nil {
		return Frame{}, b.broken
	}
	if b.frame.ID == after {
		return Frame{ID: after}, nil
	}
	return b.frame, nil
}
func (b *fakeBackend) Tap(_ context.Context, i int, x, y float64, _ ScreenCheck) error {
	return b.call("tap %d %g %g", i, x, y)
}
func (b *fakeBackend) Swipe(_ context.Context, i int, x, y, toX, toY float64, ms int, _ ScreenCheck) error {
	return b.call("swipe %d %g %g %g %g %d", i, x, y, toX, toY, ms)
}
func (b *fakeBackend) Key(_ context.Context, i int, key string) error {
	return b.call("key %d %s", i, key)
}
func (b *fakeBackend) Type(_ context.Context, i int, ops []typing.Op) error {
	if len(ops) == 1 && ops[0].Text != "" {
		return b.call("text %d %s", i, ops[0].Text)
	}
	return b.call("typing %d %v", i, ops)
}
func (b *fakeBackend) Touch(_ context.Context, i int, device string, fingers []Finger, _ ScreenCheck) error {
	return b.call("touch %d %t %v", i, device != "", fingers)
}
func (b *fakeBackend) TypingDone(i int) { b.call("typing_end %d", i) }

func prefixes(list ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, p := range list {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}

type fixture struct {
	t     *testing.T
	s     *Server
	net   *memNet
	clock *clock
	back  *fakeBackend
	path  string
	mod   *fakeModules // remote_test.go

	mu       sync.Mutex
	adapters []Adapter
	log      bytes.Buffer
	changes  int

	watchChanged func()
}

// trusted is a network Windows has as 专用.
func trusted(id string) *Network { return &Network{ID: id, Name: "network " + id} }

func home() []Adapter {
	return []Adapter{
		{Name: "Ethernet", Description: "Realtek PCIe GbE Family Controller", Physical: true, Addresses: prefixes("192.168.1.20/24"), Gateway: netip.MustParseAddr("192.168.1.1"), Net: trusted("home")},
		{Name: "Tailscale", Description: "Tailscale Tunnel", Addresses: prefixes("100.101.102.103/32"), Net: &Network{ID: "ts", Name: "Tailscale", Public: true}},
		{Name: "Loopback", Description: "Software Loopback Interface 1", Addresses: prefixes("127.0.0.1/8")},
		{Name: "vEthernet (Default Switch)", Description: "Hyper-V Virtual Ethernet Adapter", Addresses: prefixes("172.17.0.1/20")},
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, path: filepath.Join(t.TempDir(), "phone-test.json"), adapters: home(),
		net:   &memNet{open: map[netip.AddrPort]*memListener{}, busy: map[int]bool{}},
		mod:   &fakeModules{},
		clock: &clock{at: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)},
		back: &fakeBackend{list: []Instance{{Index: 0, Title: "one", State: "on"}, {Index: 3, Title: "two", State: "off"}},
			frame: Frame{JPEG: []byte("picture 1"), Width: 1280, Height: 720, ID: "1"}}}
	f.open()
	return f
}

// open starts a server on the fixture's file, as a new manager would.
func (f *fixture) open() {
	f.t.Helper()
	var asked atomic.Int32 // how often it wanted to know the time
	s, err := New(Options{Path: f.path, Backend: f.back, Supported: true,
		Files: fstest.MapFS{"index.html": {Data: []byte("<p>page")}, "js/app.js": {Data: []byte("1")},
			"dev/mock.js": {Data: []byte("mock")}, "notes.md": {Data: []byte("notes")}},
		Log: logx.New(func(_ logx.Level, msg string) {
			f.mu.Lock()
			fmt.Fprintln(&f.log, msg)
			f.mu.Unlock()
		}),
		Changed: func() {
			f.mu.Lock()
			f.changes++
			watch := f.watchChanged
			f.mu.Unlock()
			if watch != nil {
				watch()
			}
		},
		Now: func() time.Time { asked.Add(1); return f.clock.now() }, Listen: f.net.listen, Every: time.Hour, StartModule: f.mod.start,
		Adapters: func() ([]Adapter, error) { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.adapters), nil }})
	if err != nil {
		f.t.Fatal(err)
	}
	f.s = s
	before := asked.Load()
	s.Start()
	f.t.Cleanup(s.Close)
	// The first look is made in the background. It is waited for even while switched off: a test that changes the network would
	// else have it come in at any moment, as one look more than the test made.
	eventually(f.t, "it has looked at the network", func() bool { return asked.Load() > before })
	s.looking.Lock()
	defer s.looking.Unlock()
}

func (f *fixture) logged() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.log.String()
}

func (f *fixture) on() *fixture {
	f.t.Helper()
	yes := true
	if err := f.s.Set(&yes, nil); err != nil {
		f.t.Fatal(err)
	}
	return f
}

// move carries the computer to where it has these adapters.
func (f *fixture) move(to ...Adapter) {
	f.mu.Lock()
	f.adapters = to
	f.mu.Unlock()
	f.s.check()
}

// openPage is what the manager's page says while it shows the QR code.
func (f *fixture) openPage() PairingView {
	f.t.Helper()
	yes := true
	if err := f.s.Pairing(&yes, false); err != nil {
		f.t.Fatal(err)
	}
	v := f.s.View()
	if v.Pairing == nil {
		f.t.Fatalf("no codes: %+v", v)
	}
	return *v.Pairing
}

// handset is a phone's browser: it keeps its cookies.
type handset struct {
	f      *fixture
	from   string
	host   string
	client *http.Client
	cookie string
	way    string // through the module (remote_test.go)
}

func (f *fixture) phone(from string) *handset {
	h := &handset{f: f, from: from, host: lanHost}
	tr := &http.Transport{DisableCompression: true, DialContext: func(ctx context.Context, _, to string) (net.Conn, error) {
		return f.net.dial(ctx, from, to)
	}}
	h.client = &http.Client{Transport: tr, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	f.t.Cleanup(tr.CloseIdleConnections)
	return h
}

type change func(*http.Request)

func header(k, v string) change {
	return func(r *http.Request) {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
}

// send is a request as the phone's page makes it, with what a test changes about it.
func (h *handset) send(method, path, body string, changes ...change) (*http.Response, error) {
	r, err := http.NewRequest(method, "http://"+h.host+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		r.Header.Set("Origin", "http://"+h.host)
	}
	if strings.Contains(path, "/screen") {
		r.Header.Set("X-ModAVD", "1")
	}
	r.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 14; 23127PN0CC Build/UKQ1) AppleWebKit/537.36")
	if h.cookie != "" {
		r.Header.Set("Cookie", h.cookie)
	}
	if h.way != "" {
		r.Host, r.URL.Host = h.host, "manager" // one connection for both ways
		r.Header.Set(remotemodule.WayHeader, h.way)
		r.Header.Set(remotemodule.PeerHeader, "100.64.0.9:40000")
		if h.way == "public" && r.Header.Get("Origin") != "" {
			r.Header.Set("Origin", "https://"+h.host)
		}
	}
	for _, c := range changes {
		c(r)
	}
	return h.client.Do(r)
}

type reply1 struct {
	status int
	header http.Header
	body   string
	Error  struct {
		Code string `json:"code"`
		Left int    `json:"left"`
	} `json:"error"`
}

func (h *handset) do(method, path, body string, changes ...change) reply1 {
	h.f.t.Helper()
	res, err := h.send(method, path, body, changes...)
	if err != nil {
		h.f.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	out := reply1{status: res.StatusCode, header: res.Header, body: string(data)}
	json.Unmarshal(data, &out)
	return out
}

func (h *handset) want(status int, code, method, path, body string, changes ...change) reply1 {
	h.f.t.Helper()
	got := h.do(method, path, body, changes...)
	if got.status != status || got.Error.Code != code {
		h.f.t.Fatalf("%s %s %s: %d %s, want %d %q", method, path, body, got.status, got.body, status, code)
	}
	return got
}

func (h *handset) pairWith(body string) reply1 {
	h.f.t.Helper()
	got := h.want(200, "", "POST", "/r/pair", body)
	for _, c := range (&http.Response{Header: got.header}).Cookies() {
		h.cookie = c.Name + "=" + c.Value
	}
	if h.cookie == "" {
		h.f.t.Fatal("no cookie")
	}
	return got
}

// paired is a phone that has just been let in.
func (f *fixture) paired(from string) (*handset, string) {
	f.t.Helper()
	h := f.phone(from)
	h.pairWith(`{"secret":"` + f.openPage().Secret + `"}`)
	devices := f.s.View().Devices
	return h, devices[len(devices)-1].ID
}

// ---- streams -----------------------------------------------------------------------------------------------------

type sse struct {
	t    *testing.T
	body io.ReadCloser
	r    *bufio.Reader
}

func (h *handset) events() *sse {
	h.f.t.Helper()
	res, err := h.send("GET", "/r/events", "", func(r *http.Request) { r.Header.Set("Accept", "text/event-stream") })
	if err != nil || res.StatusCode != 200 {
		h.f.t.Fatalf("events: %v %v", res, err)
	}
	h.f.t.Cleanup(func() { res.Body.Close() })
	return &sse{h.f.t, res.Body, bufio.NewReader(res.Body)}
}

// next is the next event; "" at the end of the stream.
func (s *sse) next() (name, data string) {
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return "", ""
		}
		line = strings.TrimSuffix(line, "\n")
		if v, ok := strings.CutPrefix(line, "event: "); ok {
			name = v
		} else if v, ok := strings.CutPrefix(line, "data: "); ok {
			data = v
		} else if line == "" && name != "" {
			return name, data
		}
	}
}

func (s *sse) want(name, data string) {
	s.t.Helper()
	if n, d := s.next(); n != name || data != "" && d != data {
		s.t.Fatalf("event %q %q, want %q %q", n, d, name, data)
	}
}

type pictures struct {
	t    *testing.T
	body io.ReadCloser
}

func (h *handset) screen(query string) *pictures {
	h.f.t.Helper()
	res, err := h.send("GET", "/r/instances/"+query, "")
	if err != nil || res.StatusCode != 200 {
		h.f.t.Fatalf("screen: %+v %v", res, err)
	}
	h.f.t.Cleanup(func() { res.Body.Close() })
	return &pictures{h.f.t, res.Body}
}

func (p *pictures) next() (kind int, body string) {
	var head [5]byte
	if _, err := io.ReadFull(p.body, head[:]); err != nil {
		return -1, ""
	}
	data := make([]byte, binary.BigEndian.Uint32(head[:]))
	if _, err := io.ReadFull(p.body, data); err != nil {
		return -1, ""
	}
	return int(head[4]), string(data)
}

func (p *pictures) want(kind int, body string) {
	p.t.Helper()
	if k, b := p.next(); k != kind || b != body {
		p.t.Fatalf("message %d %q, want %d %q", k, b, kind, body)
	}
}

// over: the stream says why and ends.
func (p *pictures) over(why string) {
	p.t.Helper()
	p.want(kindEnd, `{"why":"`+why+`"}`)
	if k, b := p.next(); k != -1 {
		p.t.Fatalf("after the end: %d %q", k, b)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

func (f *fixture) file() string {
	data, err := os.ReadFile(f.path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}
