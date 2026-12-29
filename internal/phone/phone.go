// Package phone lets a phone in the same network see and use the instances in its browser (ModAVD/ModAVD#827): the phone
// port, who may connect to it, how a phone is paired, and what a paired phone may do.
//
// It is not the manager's own port. It has its own listeners, routes, cookie and keys, and reaches the instances only
// through Backend, which can do no more than what the phone's page offers: a route that is forgotten here is something a
// phone cannot do. The manager's page controls it through the methods of Server.
//
// It is for the LAN only, and off until the user switches it on. Then it listens on the private addresses of the network
// cards, never on 127.0.0.1, on all addresses or on a virtual adapter, and answers only neighbours in the same network:
// nothing that came through a tunnel or a port mapping on this computer, nothing from the internet. In a LAN that Windows
// has as a public network it listens only when the user has chosen that network.
//
// The one exception is a program that is not part of ModAVD, which the user has built and imported: remote.go.
package phone

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/remotemodule"
	"modavd/internal/typing"
)

// Instance is what a phone gets to know of one instance.
type Instance struct {
	Index    int       `json:"index"`
	Title    string    `json:"title"`
	State    string    `json:"state"` // on, off, boot, grace, stop, create, fail, half or blocked
	Portrait bool      `json:"portrait"`
	Progress *Progress `json:"progress,omitempty"`
	Note     string    `json:"note"`
	// NoText is why a running instance takes no text: the code POST …/input would answer with. Empty: as far as is known, it does.
	NoText string `json:"no_text,omitempty"`
	// Touch: it takes fingers while they move (Backend.Touch). Without it a gesture is sent when it is over.
	Touch bool `json:"touch,omitempty"`
}

// Finger is one that is on the picture, X and Y the share of it (0–1).
type Finger struct {
	ID int64   `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
}

// Progress of a boot, a creation or a shutdown; what is not known is left out.
type Progress struct {
	Step  string   `json:"step,omitempty"`
	Share *float64 `json:"share,omitempty"`
	LeftS *int     `json:"left_s,omitempty"`
}

// Frame is one picture. JPEG is nil when it is still the one the caller has.
type Frame struct {
	JPEG          []byte
	Width, Height int
	ID            string
	Layout        string // source layout, independent of JPEG size, empty if unknown
}

// ScreenCheck verifies that the phone is still watching the current layout.
// Call inside the instance's input action, just before mapping coordinates.
type ScreenCheck func(layout string) bool

// Backend is all a phone can reach. Errors other than a *Refusal are logged by it and reach the phone as "internal".
type Backend interface {
	Instances(ctx context.Context) ([]Instance, error)
	Start(ctx context.Context, i int) error // without the emulator's window
	Stop(ctx context.Context, i int) error  // the normal shutdown, after three seconds
	Cancel(ctx context.Context, i int) error
	Thumb(ctx context.Context, i, edge int) (Frame, error)
	Frame(ctx context.Context, i, edge, quality int, after string) (Frame, error)
	Tap(ctx context.Context, i int, x, y float64, matches ScreenCheck) error
	Swipe(ctx context.Context, i int, x, y, toX, toY float64, ms int, matches ScreenCheck) error
	Key(ctx context.Context, i int, key string) error
	// Touch says which fingers of a phone are on the picture now. None lifts them all and needs no matching screen.
	Touch(ctx context.Context, i int, device string, fingers []Finger, matches ScreenCheck) error
	// Type puts text and keys into the field that has the focus. What is typed next may use the same connection to the
	// instance's IME: TypingDone lets go of it.
	Type(ctx context.Context, i int, ops []typing.Op) error
	TypingDone(i int)
}

// Refusal is an answer the phone's page has words for.
type Refusal struct {
	Status int
	Code   string
	Left   int // pair_wrong: tries left
}

func (r *Refusal) Error() string { return r.Code }

func refuse(status int, code string) *Refusal { return &Refusal{Status: status, Code: code} }

// Refuse is a Backend's error with a code of the phone's page.
func Refuse(status int, code string) error { return refuse(status, code) }

// Options of New.
type Options struct {
	Path    string // the settings file
	Backend Backend
	Files   fs.FS // the phone's page
	Log     *logx.Logger
	// Supported is false where instances cannot be shown to a phone (no shared-memory pictures): it then stays off.
	Supported bool
	// Changed is called after View has changed. It must not call back into the Server's methods other than View.
	Changed func()

	// For tests.
	Now      func() time.Time
	Adapters func() ([]Adapter, error)
	Listen   func(addr netip.AddrPort) (net.Listener, error)
	Every    time.Duration
	// StartModule runs the imported module of a folder, if it has this sum.
	StartModule func(dir, sum string, public bool) (*remotemodule.Process, error)
}

const (
	checkEvery   = 5 * time.Second // the network, and what has run out
	suggestTries = 50
	// blindMax: one failed look may be a hiccup (a busy computer answers late) and is not worth cutting the phones off. After three, 10 to 15 seconds, the
	// computer may well be somewhere else, and a LAN nobody can vouch for is not listened on.
	blindMax = 3
)

// Server is the phone port and everything about the phones.
type Server struct {
	opt   Options
	log   *logx.Logger
	now   func() time.Time
	files map[string]*file
	mux   *http.ServeMux
	conns *connList
	stop  chan struct{}
	done  chan struct{}
	begun bool

	// looking is held over a look at the network and what follows from it, so that an older look never comes after a newer
	// one. It is taken before mu, which nobody holds during a look: Windows may take its time to answer.
	looking sync.Mutex
	// modules is held over an import, a removal and a switch of the module; before mu.
	modules sync.Mutex

	mu       sync.Mutex
	set      settings
	dirty    bool // the file is behind (it could not be written)
	closed   bool
	pair     pairing
	removed  map[string]undo
	limits   map[string]*limit
	streams  map[*stream]bool
	ports    []*port
	own      map[netip.Addr]bool
	problem  string // View.Error, but for "unsupported"
	suggest  int
	networks []NetworkView        // as the last look found them
	blind    int                  // looks in a row that could not read the network cards, or the networks they are in
	sure     []Adapter            // what the last look that could read both has found
	saved    map[string]time.Time // the last use of a phone as the file has it
	loggedAt map[string]time.Time
	remote   remote
	unread   bool // load has failed with errUnread; set once in New

	httpLog httpLog
}

type undo struct {
	device device
	until  time.Time
}

// limit of what one phone may ask for.
type limit struct {
	input   bucket
	touch   bucket
	thumbs  bucket
	screens bucket
	waiting int
}

// port is one address the server listens on, or one way of the module.
type port struct {
	addr   Address
	via    string // remotemodule.WayMesh or WayPublic; "": the LAN
	number int
	host   string // what Host has to be
	origin string
	srv    *http.Server
	ln     net.Listener
	gone   atomic.Bool // closed on purpose
}

// New reads the settings; Start opens the port when they say so.
func New(opt Options) (*Server, error) {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Adapters == nil {
		opt.Adapters = adapters
	}
	if opt.Listen == nil {
		opt.Listen = func(a netip.AddrPort) (net.Listener, error) { return net.Listen("tcp4", a.String()) }
	}
	if opt.StartModule == nil {
		opt.StartModule = remotemodule.Start
	}
	if opt.Every == 0 {
		opt.Every = checkEvery
	}
	if opt.Log == nil {
		opt.Log = logx.Nop()
	}
	if opt.Changed == nil {
		opt.Changed = func() {}
	}
	files, err := loadFiles(opt.Files)
	if err != nil {
		return nil, err
	}
	s := &Server{
		opt: opt, log: opt.Log, now: opt.Now, files: files, conns: newConnList(),
		stop: make(chan struct{}), done: make(chan struct{}),
		removed: map[string]undo{}, limits: map[string]*limit{}, streams: map[*stream]bool{},
		saved: map[string]time.Time{}, loggedAt: map[string]time.Time{},
		httpLog: httpLog{log: opt.Log, now: opt.Now},
		remote:  remote{strangers: map[string]int{}, phones: map[string]int{}, wake: make(chan struct{}, 1), over: make(chan struct{})},
	}
	s.set = defaults()
	if opt.Supported {
		if s.set, err = load(opt.Path, s.now()); err != nil {
			s.unread = errors.Is(err, errUnread)
			s.log.Warnf("无法读取手机访问设置，本次不启用手机访问，也不使用已有配对")
			s.log.Infof("%s", logx.Private(errs.LogText(err)))
		}
	}
	for _, d := range s.set.Devices {
		s.saved[d.ID] = d.Seen
	}
	s.routes()
	return s, nil
}

// Start begins listening when the user has switched it on, and keeps up with the network.
func (s *Server) Start() {
	if !s.opt.Supported {
		return
	}
	s.mu.Lock()
	s.begun = true
	if s.set.Remote != nil { // before the module starts with a way from the internet that may have run out meanwhile
		s.checkRemote(s.now())
	}
	s.mu.Unlock()
	go s.runRemote()
	go func() {
		defer close(s.done)
		s.check() // here, so that the manager's window does not wait for it
		t := time.NewTicker(s.opt.Every)
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
				s.check()
			}
		}
	}()
}

// Close ends everything: the manager exits.
func (s *Server) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.stop)
	begun := s.begun
	for _, d := range s.set.Devices {
		s.dirty = s.dirty || begun && !d.Seen.Equal(s.saved[d.ID])
	}
	if s.dirty {
		s.save()
	}
	for _, p := range s.ports {
		p.gone.Store(true)
		p.ln.Close()
	}
	gone := s.silence(s.ports)
	s.ports = nil
	s.mu.Unlock()
	gone()
	if begun {
		<-s.done
		<-s.remote.over
	}
}

// On: the user has switched it on. The manager then stays, window or not.
func (s *Server) On() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set.Enabled && !s.closed
}

// Watching: a phone is connected and wants to know how the instances are.
func (s *Server) Watching() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.streams) > 0
}

// Notify: an instance, or a task on one, has changed.
func (s *Server) Notify() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notify("")
}

// notify wakes the event streams, of one phone or of all ("").
func (s *Server) notify(device string) {
	for st := range s.streams {
		if st.index < 0 && (device == "" || st.device == device) {
			st.wake()
		}
	}
}

// ---- the port ----------------------------------------------------------------------------------------------------

// noNetworks comes with the adapters when only the networks they are in could not be read.
type noNetworks struct{ error }

// assumed is found, with the networks the last sure look has seen for the adapters that are as they were then.
func (s *Server) assumed(found []Adapter) []Adapter {
	out := slices.Clone(found)
	for k := range out {
		if at := slices.IndexFunc(s.sure, out[k].sameBut); at >= 0 {
			out[k].Net = s.sure[at].Net
		}
	}
	return out
}

// onlyOpen takes the LANs out of around that are not listened on now: an assumption keeps a port, it opens none.
func (s *Server) onlyOpen(around surroundings) surroundings {
	around.addresses = slices.DeleteFunc(around.addresses, func(a Address) bool {
		if slices.ContainsFunc(s.ports, func(p *port) bool { return p.addr == a && p.number == s.set.Port }) {
			return false
		}
		around.networks = slices.DeleteFunc(around.networks, func(n NetworkView) bool { return n.State == netAllowed && n.ID == a.Place })
		around.networks = append(around.networks, NetworkView{Adapter: a.Name, State: netUnknown})
		return true
	})
	return around
}

// listen makes the open ports the ones the settings and the network (what Options.Adapters has just said) ask for. mu is
// held, and looking unless it is off. It returns whether View is another one now.
func (s *Server) listen(found []Adapter, err error) bool {
	before := s.listening()
	if !s.set.Enabled || s.closed || !s.begun {
		s.close(func(*port) bool { return true })
		s.problem, s.suggest, s.networks, s.blind, s.sure = "", 0, nil, 0, nil
		return before != s.listening()
	}
	var unsure noNetworks
	if err != nil && !errors.As(err, &unsure) {
		s.logSome("adapters", logx.Warn, "手机访问：读不出电脑的网卡: "+err.Error())
		if s.blind++; s.blind >= blindMax {
			s.closeLANs()
		}
		if len(s.ports) == 0 && s.problem == "" {
			s.problem = "network_unknown"
		}
		return before != s.listening()
	}
	s.own = ownAddresses(found)
	var around surroundings
	if err == nil {
		s.blind, s.sure = 0, found
		around = usable(found, s.set.Networks)
	} else {
		s.logSome("networks", logx.Warn, "手机访问：读不出网络的类型: "+unsure.Error())
		if s.blind++; s.blind < blindMax {
			found = s.assumed(found)
		}
		around = s.onlyOpen(usable(found, s.set.Networks))
	}
	want := around.addresses
	s.networks = around.networks
	s.close(func(p *port) bool {
		return p.number != s.set.Port || !slices.ContainsFunc(want, func(a Address) bool { return a == p.addr })
	})
	problem := around.problem()
	if problem != "" && problem != s.problem {
		s.log.Infof("手机访问：没有可以监听的网络（%s）", problem)
	}
	for _, a := range want {
		if slices.ContainsFunc(s.ports, func(p *port) bool { return p.addr == a }) {
			continue
		}
		at := netip.AddrPortFrom(a.IP, uint16(s.set.Port))
		ln, err := s.opt.Listen(at)
		if err != nil {
			if inUse(err) {
				problem = "port_in_use"
				if s.suggest == 0 {
					s.suggest = s.freePort(a.IP)
				}
			}
			s.logSome("listen "+at.String(), logx.Warn, "手机访问：监听不了"+logx.Private(at.String()+"，"+err.Error()))
			continue
		}
		s.serve(a, ln)
		s.log.Infof("手机访问：开始监听%s", logx.Private(a.Name+"，"+at.String()))
	}
	if problem != "port_in_use" {
		s.suggest = 0
	}
	s.problem = problem
	return before != s.listening()
}

// closeLANs: nothing is known of the LANs any more.
func (s *Server) closeLANs() {
	s.networks = slices.DeleteFunc(slices.Clone(s.networks), func(n NetworkView) bool { return n.State == netAllowed }) // it is one of the ports
	for _, p := range s.ports {
		s.networks = append(s.networks, NetworkView{Adapter: p.addr.Name, State: netUnknown})
	}
	s.close(func(*port) bool { return true })
}

// listening is what View says about the ports, to tell whether it has changed.
func (s *Server) listening() string {
	out := s.problem + " " + strconv.Itoa(s.suggest)
	for _, p := range s.ports {
		out += " " + p.addr.Name + "=" + p.origin
	}
	return out + fmt.Sprintf(" %q", s.networks)
}

// inUse: another program has the port, or Windows keeps it for itself.
func inUse(err error) bool {
	const wsaeacces, wsaeaddrinuse = syscall.Errno(10013), syscall.Errno(10048)
	return errors.Is(err, wsaeaddrinuse) || errors.Is(err, wsaeacces) || errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.EACCES)
}

// freePort is a port after the current one that is free on ip now; 0 when none is.
func (s *Server) freePort(ip netip.Addr) int {
	for n := s.set.Port + 1; n <= min(65535, s.set.Port+suggestTries); n++ {
		if ln, err := s.opt.Listen(netip.AddrPortFrom(ip, uint16(n))); err == nil {
			ln.Close()
			return n
		}
	}
	return 0
}

func (s *Server) serve(a Address, ln net.Listener) {
	p := &port{addr: a, ln: ln, number: s.set.Port, host: netip.AddrPortFrom(a.IP, uint16(s.set.Port)).String()}
	p.origin = "http://" + p.host
	p.srv = &http.Server{
		Handler:                      http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handle(p, w, r) }),
		ReadHeaderTimeout:            5 * time.Second,
		IdleTimeout:                  60 * time.Second,
		WriteTimeout:                 30 * time.Second, // a whole answer; the streams set their own for every message
		MaxHeaderBytes:               16 << 10,
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     log.New(&s.httpLog, "", 0),
		ConnContext:                  func(ctx context.Context, c net.Conn) context.Context { return context.WithValue(ctx, connKey{}, c) },
	}
	s.ports = append(s.ports, p)
	guarded := &listener{Listener: ln, conns: s.conns,
		admits: func(peer netip.Addr) bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return a.admits(peer, s.own)
		},
		refused: func(peer netip.Addr) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.logSome("stranger", logx.Warn, "手机访问：拒绝了不是从同一网络来的连接（转发、隧道或公网）"+logx.Private(peer.String()))
		}}
	go func() {
		if err := p.srv.Serve(guarded); err != nil && !p.gone.Load() {
			s.log.Warnf("手机访问：监听停了%s", logx.Private(p.host+"，"+err.Error()))
		}
	}()
}

type connKey struct{}

// close shuts the ports that are not wanted any more. The lock is held; the phones on them are told, then cut off.
func (s *Server) close(unwanted func(*port) bool) {
	var gone, kept []*port
	for _, p := range s.ports {
		if unwanted(p) {
			p.gone.Store(true)
			p.ln.Close() // nobody new, and the address is free at once
			gone = append(gone, p)
		} else {
			kept = append(kept, p)
		}
	}
	s.ports = kept
	if len(gone) > 0 {
		go s.silence(gone)()
	}
}

// silence tells the streams on these ports that it is over. The lock is held for that; the function it returns, to be
// called without the lock, waits a moment for them and cuts everything.
func (s *Server) silence(ports []*port) func() {
	for st := range s.streams {
		if slices.Contains(ports, st.port) {
			st.end("off")
		}
	}
	wait := s.waitFor(ports)
	return func() {
		wait()
		for _, p := range ports {
			p.srv.Close()
		}
	}
}

// hush is silence for ways of the module, whose server they share with others.
func (s *Server) hush(ways []*port) func() {
	for st := range s.streams {
		if slices.Contains(ways, st.port) {
			st.end("off")
		}
	}
	return s.waitFor(ways)
}

// waitFor waits a moment until no stream on these ports is left.
func (s *Server) waitFor(ports []*port) func() {
	return func() {
		for deadline := time.Now().Add(goodbye); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			s.mu.Lock()
			left := false
			for st := range s.streams {
				left = left || slices.Contains(ports, st.port)
			}
			s.mu.Unlock()
			if !left {
				break
			}
		}
	}
}

// check runs every few seconds: the network may be another one, and time has passed.
func (s *Server) check() {
	s.looking.Lock()
	defer s.looking.Unlock()
	var found []Adapter
	var err error
	if s.On() {
		found, err = s.opt.Adapters()
	}
	s.mu.Lock()
	now := s.now()
	changed := s.pair.expire(now)
	for id, u := range s.removed {
		if !now.Before(u.until) {
			delete(s.removed, id)
		}
	}
	for st := range s.streams { // a phone that looks at an instance is in use
		if d := s.set.deviceByID(st.device); d != nil && st.index >= 0 {
			d.Seen = now
		}
	}
	for _, d := range slices.Clone(s.set.Devices) {
		if d.over(now) {
			s.set.drop(d.ID)
			s.cut(d.ID, "expired")
			if d.Via != "" {
				s.log.Infof("手机访问：一台通过远程访问模块连接的手机已满 30 天，配对已失效%s", logx.Private(d.Name))
				changed, s.dirty = true, true
				continue
			}
			s.log.Infof("手机访问：一台手机 30 天没有使用，配对已失效%s", logx.Private(d.Name))
			changed, s.dirty = true, true
		} else if d.Seen.Sub(s.saved[d.ID]) >= seenEvery {
			s.dirty = true
		}
	}
	changed = s.checkRemote(now) || changed
	if s.dirty {
		s.save()
	}
	changed = s.listen(found, err) || changed
	s.mu.Unlock()
	if changed {
		s.opt.Changed()
	}
}

// save writes the settings; when that fails the next check tries again.
func (s *Server) save() error {
	if !s.opt.Supported {
		return nil
	}
	err := s.set.save(s.opt.Path)
	s.dirty = err != nil
	if err != nil {
		s.logSome("save", logx.Warn, "无法保存手机访问设置")
		s.logSome("save-detail", logx.Info, errs.LogText(err))
		return errs.Wrap(errs.Internal, err, "无法保存手机访问设置").WithOutput(err.Error())
	}
	clear(s.saved)
	for _, d := range s.set.Devices {
		s.saved[d.ID] = d.Seen
	}
	return nil
}

// cut ends what a phone has open: its streams now, its connections right after they said goodbye.
func (s *Server) cut(device, why string) {
	for st := range s.streams {
		if st.device == device {
			st.end(why)
		}
	}
	delete(s.limits, device)
	time.AfterFunc(goodbye, func() { s.conns.closeOf(device) })
}

// logSome writes a line at most once a minute per key: what a stranger can cause must not fill the log. The lock is held.
func (s *Server) logSome(key string, level logx.Level, msg string) {
	now := s.now()
	if at, ok := s.loggedAt[key]; ok && now.Sub(at) < time.Minute && !now.Before(at) {
		return
	}
	if len(s.loggedAt) > 100 {
		clear(s.loggedAt)
	}
	s.loggedAt[key] = now
	s.log.Log(level, msg)
}

// httpLog is net/http's own error log: it names addresses, so all of it stays on this computer. It has a lock of its own:
// with HTTP/2 it is written by what others wait for while they hold the server's.
type httpLog struct {
	log *logx.Logger
	now func() time.Time
	mu  sync.Mutex
	at  time.Time
}

func (h *httpLog) Write(p []byte) (int, error) {
	line, _, _ := strings.Cut(strings.TrimSpace(string(p)), "\n")
	if len(line) > 300 {
		line = line[:300]
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if now := h.now(); h.at.IsZero() || now.Sub(h.at) >= time.Minute || now.Before(h.at) {
		h.at = now
		h.log.Warnf("手机访问的 HTTP 服务报错%s", logx.Private(strings.ToValidUTF8(line, "?")))
	}
	return len(p), nil
}

// ---- the computer's page -----------------------------------------------------------------------------------------

// View is GET /api/phone.
type View struct {
	Enabled   bool `json:"enabled"`
	Port      int  `json:"port"`
	Listening bool `json:"listening"`
	// Error: "", port_in_use, public_network, network_unknown, virtual_adapter, offline or unsupported. All but the first
	// two mean that it listens nowhere.
	Error       string        `json:"error"`
	SuggestPort int           `json:"suggest_port"`
	Addresses   []AddressView `json:"addresses"`
	Networks    []NetworkView `json:"networks"`
	Pairing     *PairingView  `json:"pairing,omitempty"`
	Request     *RequestView  `json:"request,omitempty"`
	Devices     []DeviceView  `json:"devices"`
	// Remote and Confirm are only there with an imported module.
	Remote  *RemoteView  `json:"remote,omitempty"`
	Confirm *ConfirmView `json:"confirm,omitempty"`
}

type AddressView struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Via  string `json:"via,omitempty"` // mesh or public: through the module
}

type PairingView struct {
	Code      string    `json:"code"`
	Secret    string    `json:"secret"`
	ExpiresAt time.Time `json:"expires_at"`
}

type RequestView struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

type DeviceView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	LastSeen time.Time `json:"last_seen"`
	Control  bool      `json:"control"`
	Using    *int      `json:"using,omitempty"`
	Via      string    `json:"via,omitempty"` // mesh or public: it came through the module and can only view
}

func (s *Server) View() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	v := View{Enabled: s.set.Enabled, Port: s.set.Port, Listening: len(s.ports) > 0, Error: s.problem, SuggestPort: s.suggest,
		Addresses: []AddressView{}, Devices: []DeviceView{}, Networks: append([]NetworkView{}, s.networks...)}
	if !s.opt.Supported {
		v.Error = "unsupported"
		return v
	}
	for _, p := range s.ports {
		v.Addresses = append(v.Addresses, AddressView{Name: p.addr.Name, URL: p.origin})
	}
	s.remoteView(&v, now)
	s.pair.expire(now)
	if c := s.pair.set; s.set.Enabled && c.valid(now) {
		if s.pair.isOpen(now) {
			v.Pairing = &PairingView{Code: c.code, Secret: c.secret, ExpiresAt: stamp(c.expires)}
		}
		if r := s.pair.req; r != nil {
			v.Request = &RequestView{ID: r.id, Code: c.code, ExpiresAt: stamp(r.expires)}
		}
	}
	for _, d := range s.set.Devices {
		view := DeviceView{ID: d.ID, Name: d.Name, LastSeen: stamp(d.Seen), Control: d.Control, Via: d.Via}
		for st := range s.streams {
			if st.device == d.ID && st.index >= 0 {
				view.Using = &st.index
			}
		}
		v.Devices = append(v.Devices, view)
	}
	return v
}

func stamp(t time.Time) time.Time { return t.Round(0).Truncate(time.Second) }

func (s *Server) supported() error {
	if !s.opt.Supported {
		return errs.New(errs.Unsupported, "当前平台暂不支持手机访问")
	}
	return nil
}

// Set is PUT /api/phone: what is nil stays.
func (s *Server) Set(enabled *bool, port *int) error {
	if err := s.supported(); err != nil {
		return err
	}
	if enabled == nil && port == nil {
		return errs.New(errs.Usage, "缺少 enabled 或 port")
	}
	if port != nil && !validPort(*port) {
		return errs.Newf(errs.InvalidArgument, "端口必须在 %d 到 65535 之间", minPort)
	}
	var found []Adapter
	var lookErr error
	if enabled == nil || *enabled { // switching off waits for nothing
		s.looking.Lock()
		defer s.looking.Unlock()
		if enabled != nil || s.On() {
			found, lookErr = s.opt.Adapters()
		}
	}
	s.mu.Lock()
	before := s.set
	if enabled != nil {
		s.set.Enabled = *enabled
	}
	if port != nil {
		s.set.Port = *port
	}
	err := s.save()
	if err != nil {
		// nothing is opened that is not on the disk; what is switched off stays off and is saved later
		s.set.Port, s.set.Enabled = before.Port, before.Enabled && s.set.Enabled
	}
	if s.set.Port != before.Port {
		s.suggest = 0
	}
	if !s.set.Enabled {
		s.pair = pairing{quiet: s.pair.quiet, asked: s.pair.asked, wrong: s.pair.wrong, shown: s.pair.shown}
	}
	if before.Enabled != s.set.Enabled {
		if s.set.Enabled {
			s.log.Infof("手机访问已开启（端口 %d）", s.set.Port)
		} else {
			s.log.Infof("手机访问已关闭")
		}
	}
	s.listen(found, lookErr)
	s.mu.Unlock()
	s.wakeRemote()
	s.opt.Changed()
	return err
}

// ChooseNetwork is 继续使用 (true) for a public network the computer is in now, id being the one the user was shown, or the
// end of that. It is remembered for this one network; every other public one has to be chosen by itself.
func (s *Server) ChooseNetwork(id string, allow bool) error {
	if err := s.supported(); err != nil {
		return err
	}
	if !placeForm.MatchString(id) {
		return errs.New(errs.InvalidArgument, "网络编号格式错误")
	}
	s.looking.Lock()
	defer s.looking.Unlock()
	var found []Adapter
	var lookErr error
	if s.On() {
		found, lookErr = s.opt.Adapters()
	}
	s.mu.Lock()
	before := s.set.Networks
	kept := slices.DeleteFunc(slices.Clone(before), func(n string) bool { return n == id })
	if allow {
		if lookErr != nil || !slices.ContainsFunc(usable(found, nil).networks, func(n NetworkView) bool { return n.ID == id && n.State == netPublic }) {
			s.mu.Unlock()
			return errs.New(errs.NotFound, "电脑已不在这个网络中")
		}
		kept = append(kept, id)
		kept = kept[max(0, len(kept)-maxNetworks):]
	}
	s.set.Networks = kept
	err := s.save()
	if err != nil && allow {
		s.set.Networks = before // as with everything: nothing is given that is not on the disk
	}
	if !allow {
		// not left to the look below, which may have failed; a private network is opened again by it
		s.close(func(p *port) bool { return p.addr.Place == id })
		s.networks = slices.Clone(s.networks)
		for k := range s.networks {
			if n := &s.networks[k]; n.ID == id && n.State == netAllowed {
				n.State = netPublic
				if len(s.ports) == 0 {
					s.problem = "public_network"
				}
			}
		}
	}
	if err == nil {
		if allow {
			s.log.Infof("手机访问：允许在一个公用网络中使用%s", logx.Private(id))
		} else {
			s.log.Infof("手机访问：不再允许在一个公用网络中使用%s", logx.Private(id))
		}
	}
	s.listen(found, lookErr)
	s.mu.Unlock()
	s.opt.Changed()
	return err
}

// Pairing is POST /api/phone/pairing. It does nothing while the port is closed.
func (s *Server) Pairing(open *bool, renew bool) error {
	if err := s.supported(); err != nil {
		return err
	}
	if open == nil && !renew {
		return errs.New(errs.Usage, "缺少 open 或 renew")
	}
	if open != nil && !*open && renew {
		return errs.New(errs.Usage, "open 为 false 时不能换配对码")
	}
	s.mu.Lock()
	now := s.now()
	if !s.set.Enabled {
		if open != nil && !*open {
			s.pair.close(now)
		}
		s.mu.Unlock()
		return nil
	}
	before := s.pair.set
	wasOpen := s.pair.isOpen(now)
	switch {
	case renew:
		s.pair.renew(now)
	case *open:
		s.pair.open(now)
	default:
		s.pair.close(now)
	}
	changed := before != s.pair.set || wasOpen != s.pair.isOpen(now)
	s.mu.Unlock()
	if changed {
		s.opt.Changed()
	}
	return nil
}

// RefuseRequest is 拒绝 for the phone that asks.
func (s *Server) RefuseRequest(id string) error {
	if err := s.supported(); err != nil {
		return err
	}
	s.mu.Lock()
	ok := s.pair.refuseRequest(id, s.now())
	if ok {
		s.log.Infof("手机访问：拒绝了手机的连接请求")
	}
	s.mu.Unlock()
	if !ok {
		return errs.New(errs.NotFound, "这个连接请求已经不在了")
	}
	s.opt.Changed()
	return nil
}

func noDevice() error { return errs.New(errs.NotFound, "找不到这台手机") }

// SetControl is 可操作 (true) or 仅查看, from the next thing the phone asks for on.
func (s *Server) SetControl(id string, control bool) error {
	if err := s.supported(); err != nil {
		return err
	}
	s.mu.Lock()
	d := s.set.deviceByID(id)
	if d == nil {
		s.mu.Unlock()
		return noDevice()
	}
	if d.Via != "" && control {
		s.mu.Unlock()
		return errs.New(errs.Unsupported, "通过远程访问模块连接的手机只能查看")
	}
	before := d.Control
	d.Control = control
	err := s.save()
	if err != nil && control {
		d.Control = before // nothing is given that is not on the disk; what is taken away stays taken
	}
	s.notify(id)
	s.mu.Unlock()
	s.opt.Changed()
	return err
}

// Remove takes a phone's key away and cuts it off at once.
func (s *Server) Remove(id string) error {
	if err := s.supported(); err != nil {
		return err
	}
	s.mu.Lock()
	d, ok := s.set.drop(id)
	if !ok {
		s.mu.Unlock()
		return noDevice()
	}
	s.removed[id] = undo{d, s.now().Add(undoTime)}
	s.cut(id, "removed")
	s.log.Infof("手机访问：移除了一台手机%s", logx.Private(d.Name))
	err := s.save()
	s.mu.Unlock()
	s.opt.Changed()
	return err
}

// Disconnect is 断开连接: the phone loses the picture it looks at, as when another phone has taken the instance, so it does
// not come back by itself. It stays paired.
func (s *Server) Disconnect(id string) error {
	if err := s.supported(); err != nil {
		return err
	}
	s.mu.Lock()
	known := s.set.deviceByID(id) != nil
	for st := range s.streams {
		if st.device == id && st.index >= 0 {
			st.end("taken")
			delete(s.streams, st)
		}
	}
	s.mu.Unlock()
	if !known {
		return noDevice()
	}
	s.opt.Changed()
	return nil
}

// Restore is 撤销 of Remove, within ten seconds.
func (s *Server) Restore(id string) error {
	if err := s.supported(); err != nil {
		return err
	}
	s.mu.Lock()
	u, ok := s.removed[id]
	delete(s.removed, id)
	if !ok || !s.now().Before(u.until) {
		s.mu.Unlock()
		return noDevice()
	}
	if len(s.set.Devices) >= maxDevices {
		s.mu.Unlock()
		return errs.Newf(errs.Busy, "最多配对 %d 台手机", maxDevices)
	}
	s.set.Devices = append(s.set.Devices, u.device)
	err := s.save()
	if err != nil {
		s.set.drop(id)
	} else {
		s.log.Infof("手机访问：撤销了移除手机%s", logx.Private(u.device.Name))
	}
	s.mu.Unlock()
	s.opt.Changed()
	return err
}
