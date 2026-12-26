package phone

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/remotemodule"
)

// The remote access module (internal/remotemodule) brings phones that are not in the LAN. The manager has no such way of its
// own: without a file the user has built and imported, nothing in here does anything, and the phone port is as phone.go
// describes it.
//
// A phone that comes through the module gets the same routes, keys and checks as one in the LAN, with these differences:
//
//   - Where it comes from is not judged by its address but by the pipe: only the process the manager has started has it. The
//     module says which way a request came, and the request has to name the address the module has for this way (Host,
//     Origin). The key of a phone is good for the way it was paired on, and for no other.
//   - It gets in with the QR code only, not with the six digits, it cannot make the computer ask (POST /r/hello), and
//     somebody at the computer has to compare two digits and allow it.
//   - It can only view. An app in an instance reaches the computer's adb (ModAVD/ModAVD#835), so who can use an instance
//     could go on to the others. That is no one's business who is not in the house.
//   - Its key ends 30 days after the pairing, however much it is used.

const (
	// remoteLife is how long a phone that came through the module may come back.
	remoteLife = deviceIdle
	// publicIdle: the internet is shut out again when no phone has come from there for this long.
	publicIdle = 7 * 24 * time.Hour
	// confirmLife is for somebody to compare the digits at the computer and for the phone to fetch its key.
	confirmLife = 2 * time.Minute

	maxRemote          = 100 // requests at the same time
	maxRemoteStrangers = 24  // of phones without a key, for each way: the internet takes no place of the private network's

	startWait = 2 * time.Second // before the module is started again, twice as long every time
	startMax  = 5 * time.Minute
	steady    = 10 * time.Minute // it has run for this long: the next failure is a new one
)

// remoteSet is the imported module in the settings file.
type remoteSet struct {
	Sum     string `json:"sum"`
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
	Public  bool   `json:"public"`
	// PublicUsed: when a phone was last there from the internet, or when this was allowed.
	PublicUsed time.Time `json:"public_used"`
	PublicIdle bool      `json:"public_idle"` // it was switched off because nobody came
	Changed    bool      `json:"changed"`     // the file is not the one that was imported
}

var versionForm = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,32}$`)

func (r *remoteSet) check() error {
	if r != nil && (!hashForm.MatchString(r.Sum) || !versionForm.MatchString(r.Version)) {
		return errors.New("bad module entry")
	}
	return nil
}

// remote is the module as it runs now. Server.mu guards it.
type remote struct {
	running   bool
	ports     []*port
	state     string // of the module: "", starting, ready or failed
	reason    string
	canPublic bool           // the module's own settings allow it
	strangers map[string]int // requests on their way of phones without a key, by the way they came
	phones    map[string]int
	confirm   *confirm
	wake      chan struct{}
	over      chan struct{} // closed when the goroutine has ended
}

// confirm is a phone that has scanned the QR code through the module and waits for somebody at the computer.
type confirm struct {
	id      string
	number  string
	ticket  string // the hash of what only this phone knows
	name    string
	via     string
	expires time.Time
	answer  string // "", allowed or refused
}

// remoteWant is what the settings ask for; the zero value: no module.
type remoteWant struct {
	sum    string
	public bool
}

func (s *Server) remoteWant() remoteWant {
	r := s.set.Remote
	if !s.begun || s.closed || !s.set.Enabled || r == nil || !r.Enabled || r.Changed {
		return remoteWant{}
	}
	return remoteWant{r.Sum, r.Public}
}

func (s *Server) moduleDir() string { return strings.TrimSuffix(s.opt.Path, ".json") + "-module" }

func (s *Server) wakeRemote() {
	select {
	case s.remote.wake <- struct{}{}:
	default:
	}
}

// ---- the process -------------------------------------------------------------------------------------------------

// runRemote keeps the module running while the settings ask for it.
func (s *Server) runRemote() {
	defer close(s.remote.over)
	s.checkModule()
	wait := startWait
	for {
		s.mu.Lock()
		want := s.remoteWant()
		s.mu.Unlock()
		if want == (remoteWant{}) {
			wait = startWait
			if !s.sleep(0) {
				return
			}
			continue
		}
		began := time.Now()
		if again := s.runModule(want); !again {
			wait = startWait
			continue // the settings ask for something else, or for nothing
		}
		if time.Since(began) >= steady {
			wait = startWait
		}
		if !s.sleep(wait) {
			return
		}
		wait = min(2*wait, startMax)
	}
}

// sleep waits for d (0: without end) or until the settings have changed; false: the server closes.
func (s *Server) sleep(d time.Duration) bool {
	var after <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		after = t.C
	}
	select {
	case <-s.stop:
		return false
	case <-s.remote.wake:
	case <-after:
	}
	return true
}

// checkModule looks once, when the manager starts, whether the imported file is still the same. Without settings for one that
// lies there (they are broken or gone), it goes: nothing could remove it any more. Not when they only could not be read now.
func (s *Server) checkModule() {
	s.modules.Lock()
	defer s.modules.Unlock()
	s.mu.Lock()
	r := s.set.Remote
	s.mu.Unlock()
	if s.opt.Path == "" {
		return
	}
	if r == nil {
		if s.unread {
			return
		}
		if err := remotemodule.Remove(s.moduleDir()); err != nil {
			s.log.Warnf("手机访问：未能移除远程访问模块的文件")
			s.log.Infof("%s", errs.LogText(err))
		}
		return
	}
	if !r.Changed && errors.Is(remotemodule.Verify(s.moduleDir(), r.Sum), remotemodule.ErrChanged) {
		s.moduleChanged(r.Sum)
	}
}

// moduleChanged: the file is not the one with this sum any more. It is not run again.
func (s *Server) moduleChanged(sum string) {
	s.mu.Lock()
	if r := s.set.Remote; r != nil && r.Sum == sum {
		s.setRemote(func(r *remoteSet) { r.Enabled, r.Public, r.Changed = false, false, true })
		s.save()
		s.log.Warnf("手机访问：远程访问模块的文件已更改，已停用")
	}
	s.mu.Unlock()
	s.opt.Changed()
}

// setRemote changes a copy, so that what Set and others keep as "before" stays as it was. The lock is held.
func (s *Server) setRemote(change func(*remoteSet)) {
	r := *s.set.Remote
	change(&r)
	s.set.Remote = &r
}

// runModule runs the module once. It returns whether it has ended although it is still wanted.
func (s *Server) runModule(want remoteWant) bool {
	s.mu.Lock()
	if s.remoteWant() != want {
		s.mu.Unlock()
		return false
	}
	s.remote.running = true // from here on the file is held: haltModule waits
	s.mu.Unlock()
	stopped := func() {
		s.mu.Lock()
		s.remote.running = false
		s.mu.Unlock()
	}
	s.setRemoteState("starting", "", false)
	proc, err := s.opt.StartModule(s.moduleDir(), want.sum, want.public)
	if err != nil {
		stopped()
	}
	if errors.Is(err, remotemodule.ErrChanged) {
		s.moduleChanged(want.sum)
		s.setRemoteState("", "", false)
		return false
	} else if err != nil {
		s.mu.Lock()
		s.logSome("module start", logx.Warn, "手机访问：远程访问模块无法启动"+logx.Private(err.Error()))
		s.mu.Unlock()
		s.setRemoteState("failed", "", false)
		return true
	}
	s.log.Infof("手机访问：远程访问模块已启动")

	srv := s.moduleServer()
	served := make(chan struct{})
	go func() {
		defer close(served)
		srv.Serve(&oneConn{conn: proc.Conn, done: make(chan struct{})})
	}()
	heard := make(chan struct{})
	go func() {
		defer close(heard)
		s.readStatus(proc.Status, srv, want)
	}()

	again := false
	for waiting := true; waiting; {
		select {
		case <-s.stop:
			waiting = false
		case <-proc.Done:
			waiting, again = false, true
		case <-s.remote.wake:
			s.mu.Lock()
			waiting = s.remoteWant() == want
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	gone := s.closeWays(nil)
	reason := s.remote.reason
	s.mu.Unlock()
	gone()
	srv.Close()
	proc.Stop()
	<-served
	<-heard
	proc.Release()
	s.mu.Lock()
	s.closeWays(nil) // what it has still said meanwhile
	s.remote.running = false
	s.remote.confirm = nil
	again = again && s.remoteWant() == want
	if again {
		s.logSome("module end", logx.Warn, "手机访问：远程访问模块已退出，稍后重新启动")
	} else {
		s.log.Infof("手机访问：远程访问模块已停止")
	}
	s.mu.Unlock()
	if again {
		s.setRemoteState("failed", reason, false)
	} else {
		s.setRemoteState("", "", false)
	}
	return again
}

func (s *Server) setRemoteState(state, reason string, canPublic bool) {
	s.mu.Lock()
	s.remote.state, s.remote.reason, s.remote.canPublic = state, reason, canPublic
	s.mu.Unlock()
	s.opt.Changed()
}

// A module that hangs without ending answers no ping. The connection is closed then, which ends the process, and it is started again.
var (
	modulePingEvery = 30 * time.Second // without a sign of it
	modulePingWait  = 15 * time.Second
)

// moduleServer answers the module's requests. It never listens anywhere.
func (s *Server) moduleServer() *http.Server {
	var h2 http.Protocols
	h2.SetUnencryptedHTTP2(true)
	return &http.Server{
		Handler:        http.HandlerFunc(s.handleRemote),
		Protocols:      &h2,
		HTTP2:          &http.HTTP2Config{MaxConcurrentStreams: maxRemote, SendPingTimeout: modulePingEvery, PingTimeout: modulePingWait},
		WriteTimeout:   30 * time.Second, // of one answer, as on the phone port
		MaxHeaderBytes: 16 << 10,
		ErrorLog:       log.New(&s.httpLog, "", 0),
	}
}

// oneConn is a listener with one connection.
type oneConn struct {
	conn net.Conn
	once sync.Once
	mu   sync.Mutex
	done chan struct{}
}

func (l *oneConn) Accept() (net.Conn, error) {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	l.mu.Unlock()
	if c != nil {
		return c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *oneConn) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *oneConn) Addr() net.Addr { return &net.UnixAddr{Name: "module"} }

// readStatus follows what the module says about itself.
func (s *Server) readStatus(from io.Reader, srv *http.Server, want remoteWant) {
	lines := bufio.NewScanner(from)
	lines.Buffer(make([]byte, 0, 4<<10), 16<<10)
	for lines.Scan() {
		var st remotemodule.Status
		if json.Unmarshal(lines.Bytes(), &st) != nil {
			// a crash, for example. It may name addresses, so it stays on this computer.
			s.mu.Lock()
			line := strings.ToValidUTF8(lines.Text(), "?")
			s.logSome("module says", logx.Warn, "手机访问：远程访问模块报错"+logx.Private(line[:min(len(line), 300)]))
			s.mu.Unlock()
			continue
		}
		s.moduleSaid(st, srv, want)
	}
	io.Copy(io.Discard, from) // a line that is too long: nothing more is believed, but the module must not hang
}

func (s *Server) moduleSaid(st remotemodule.Status, srv *http.Server, want remoteWant) {
	var ports []*port
	if st.State == "ready" {
		for _, w := range st.Ways {
			p, ok := wayPort(w)
			if !ok || p.via == remotemodule.WayPublic && !want.public || slices.ContainsFunc(ports, func(o *port) bool { return o.via == p.via || o.host == p.host }) {
				s.mu.Lock()
				s.logSome("module way", logx.Warn, "手机访问：不使用远程访问模块给出的一个地址"+logx.Private(fmt.Sprintf("%.200q", w.Kind+" "+w.URL)))
				s.mu.Unlock()
				continue
			}
			p.srv = srv
			ports = append(ports, p)
		}
	}
	state, reason := st.State, st.Reason
	if state != "starting" && (state != "ready" || len(ports) == 0) {
		state = "failed"
	}
	if !remotemodule.Reasons[reason] {
		reason = ""
	}
	s.mu.Lock()
	if s.remoteWant() != want { // it is about to be stopped
		s.mu.Unlock()
		return
	}
	s.closeWays(ports)
	s.remote.state, s.remote.reason, s.remote.canPublic = state, reason, st.Public
	s.mu.Unlock()
	s.opt.Changed()
}

// closeWays makes want the ways of the module that are open; one that stays the same is not touched. The lock is held. The
// function it returns, to be called without the lock, waits a moment until the phones have heard of it.
func (s *Server) closeWays(want []*port) func() {
	var kept, gone []*port
	for _, p := range s.remote.ports {
		if at := slices.IndexFunc(want, func(w *port) bool { return w.via == p.via && w.origin == p.origin && w.srv == p.srv }); at >= 0 {
			kept = append(kept, p)
			want = slices.Delete(slices.Clone(want), at, at+1)
		} else {
			p.gone.Store(true)
			gone = append(gone, p)
		}
	}
	s.remote.ports = append(kept, want...)
	if c := s.remote.confirm; c != nil && !slices.ContainsFunc(s.remote.ports, func(p *port) bool { return p.via == c.via }) {
		s.remote.confirm = nil
	}
	if len(gone) == 0 {
		return func() {}
	}
	return s.hush(gone)
}

var hostForm = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+(:[0-9]{1,5})?$`)

// wayPort reads an address of the module. The internet is only taken with TLS.
func wayPort(w remotemodule.Way) (*port, bool) {
	if len(w.URL) > 300 || w.Kind != remotemodule.WayMesh && w.Kind != remotemodule.WayPublic {
		return nil, false
	}
	u, err := url.Parse(w.URL)
	if err != nil || u.Scheme != "https" && (u.Scheme != "http" || w.Kind == remotemodule.WayPublic) || u.Scheme+"://"+u.Host != w.URL || !hostForm.MatchString(u.Host) {
		return nil, false
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && (ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast()) {
		return nil, false
	}
	return &port{addr: Address{Name: w.Kind}, via: w.Kind, host: u.Host, origin: w.URL}, true
}

// ---- its requests ------------------------------------------------------------------------------------------------

// handleRemote is what a request of the module goes through before handle, which does the same as for the LAN.
func (s *Server) handleRemote(w http.ResponseWriter, r *http.Request) {
	ways, peers := r.Header.Values(remotemodule.WayHeader), r.Header.Values(remotemodule.PeerHeader)
	r.Header.Del(remotemodule.WayHeader)
	r.Header.Del(remotemodule.PeerHeader)
	r.RemoteAddr = "?"
	if len(peers) == 1 {
		if from, err := netip.ParseAddrPort(peers[0]); err == nil {
			r.RemoteAddr = from.String()
		}
	}
	s.mu.Lock()
	at := -1
	if len(ways) == 1 {
		at = slices.IndexFunc(s.remote.ports, func(p *port) bool { return p.via == ways[0] })
	}
	if at < 0 {
		s.mu.Unlock()
		answer(w, refuse(403, "closed"))
		return
	}
	p := s.remote.ports[at]
	s.mu.Unlock()
	if r.Method == http.MethodGet && r.ContentLength != 0 {
		// nobody reads it, and while the answer lasts it takes up what the connection has for everybody's
		answer(w, refuse(400, "bad_request"))
		return
	}
	s.handle(p, w, r)
}

// enter counts the requests of one phone, or of all that have no key, so that nobody can use up what there is for all.
// leave has to be called when the request is over, if it may be answered.
func (s *Server) enter(r *http.Request) (leave func(), ok bool) {
	d, known := s.deviceOf(r)
	via := portOf(r).via
	s.mu.Lock()
	defer s.mu.Unlock()
	if !known {
		if s.remote.strangers[via] >= maxRemoteStrangers {
			return nil, false
		}
		s.remote.strangers[via]++
		return func() { s.mu.Lock(); s.remote.strangers[via]--; s.mu.Unlock() }, true
	}
	if s.remote.phones[d.ID] >= maxOfPhone {
		return nil, false
	}
	s.remote.phones[d.ID]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.remote.phones[d.ID]--; s.remote.phones[d.ID] <= 0 {
			delete(s.remote.phones, d.ID)
		}
	}, true
}

type confirmBody struct {
	Confirm struct {
		Number string `json:"number"`
		Ticket string `json:"ticket,omitempty"` // only the first time
		Wait   int    `json:"wait_s"`
	} `json:"confirm"`
}

// pairRemote is POST /r/pair through the module: first with the string of the QR code, then again and again with the ticket
// that was the answer, until somebody at the computer has decided.
func (s *Server) pairRemote(w http.ResponseWriter, r *http.Request, p *port, secret, code, ticket string) {
	switch {
	case code != "" && secret == "" && ticket == "":
		answer(w, refuse(403, "scan")) // six digits are not enough for a stranger, and guessing them costs nobody a try
	case secret != "" && code == "" && ticket == "":
		s.askConfirm(w, r, p, secret)
	case ticket != "" && code == "" && secret == "":
		s.fetchKey(w, r, p, ticket)
	default:
		answer(w, refuse(400, "bad_request"))
	}
}

func (s *Server) askConfirm(w http.ResponseWriter, r *http.Request, p *port, secret string) {
	old, known := s.deviceOf(r)
	name, who := nameOf(r.UserAgent()), logx.Private(nameOf(r.UserAgent())+"，"+peerOf(r))
	s.mu.Lock()
	now := s.now()
	s.expireConfirm(now)
	no := s.pair.try(secret, "", now)
	switch {
	case no != nil:
		s.logSome("pair "+no.Code, logx.Warn, "手机访问：配对失败（"+no.Code+"）"+who)
	case p.gone.Load():
		no = refuse(403, "closed")
	case s.remote.confirm != nil:
		no = refuse(429, "slow_down") // one after the other; the code stays good
	case len(s.set.Devices) >= maxDevices && !(known && s.set.deviceByID(old.ID) != nil):
		no = refuse(403, "pair_full")
	}
	if no != nil {
		s.mu.Unlock()
		answer(w, no)
		return
	}
	s.pair.take()
	n, err := rand.Int(rand.Reader, big.NewInt(100))
	if err != nil {
		panic(err) // crypto/rand does not fail
	}
	ticket := randomText(32)
	c := &confirm{id: randomHex(8), number: fmt.Sprintf("%02d", n), ticket: hashKey(ticket), name: name, via: p.via, expires: now.Add(confirmLife)}
	s.remote.confirm = c
	s.log.Infof("手机访问：有手机请求通过远程访问模块连接%s", who)
	s.mu.Unlock()
	s.opt.Changed()
	var out confirmBody
	out.Confirm.Number, out.Confirm.Ticket, out.Confirm.Wait = c.number, ticket, int(confirmLife/time.Second)
	reply(w, 202, out)
}

func (s *Server) fetchKey(w http.ResponseWriter, r *http.Request, p *port, ticket string) {
	old, known := s.deviceOf(r)
	s.mu.Lock()
	now := s.now()
	s.expireConfirm(now)
	c := s.remote.confirm
	if c == nil || c.via != p.via || len(ticket) > 128 || subtle.ConstantTimeCompare([]byte(hashKey(ticket)), []byte(c.ticket)) != 1 {
		s.mu.Unlock()
		answer(w, refuse(403, "pair_over"))
		return
	}
	switch c.answer {
	case "":
		var out confirmBody
		out.Confirm.Number, out.Confirm.Wait = c.number, int(c.expires.Sub(now)/time.Second)
		s.mu.Unlock()
		reply(w, 202, out)
		return
	case "refused":
		s.remote.confirm = nil
		s.mu.Unlock()
		answer(w, refuse(403, "refused"))
		return
	}
	s.remote.confirm = nil
	d, key, no := s.addDevice(r, c.name, c.via, old.ID, known)
	s.mu.Unlock()
	s.opt.Changed()
	if no != nil {
		answer(w, no)
		return
	}
	s.setCookie(w, r, key, d)
	reply(w, 200, struct {
		Device deviceState `json:"device"`
	}{d.state()})
}

// expireConfirm: the lock is held. It returns whether View is another one now.
func (s *Server) expireConfirm(now time.Time) bool {
	if c := s.remote.confirm; c != nil && !now.Before(c.expires) {
		s.remote.confirm = nil
		return c.answer == ""
	}
	return false
}

// ---- the computer's page -----------------------------------------------------------------------------------------

// RemoteView is the imported module; there is none in View without it.
type RemoteView struct {
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
	// State: off, starting, ready, failed, or changed: the file is another one, so it has to be imported again.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"` // one of remotemodule.Reasons, with failed
	// Public: phones may come from the internet; CanPublic: the module's own settings allow that as well.
	Public     bool `json:"public"`
	CanPublic  bool `json:"can_public"`
	PublicIdle bool `json:"public_idle"` // it was switched off after a week without a phone
}

// ConfirmView is a phone somebody at the computer has to allow.
type ConfirmView struct {
	ID        string    `json:"id"`
	Number    string    `json:"number"`
	Name      string    `json:"name"`
	Via       string    `json:"via"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (s *Server) remoteView(v *View, now time.Time) {
	r := s.set.Remote
	if r == nil {
		return
	}
	out := &RemoteView{Version: r.Version, Enabled: r.Enabled, State: "off", Public: r.Public, CanPublic: s.remote.canPublic, PublicIdle: r.PublicIdle}
	switch {
	case r.Changed:
		out.State = "changed"
	case r.Enabled && s.set.Enabled:
		out.State, out.Reason = s.remote.state, s.remote.reason
		if out.State == "" {
			out.State = "starting"
		}
	}
	v.Remote = out
	for _, p := range s.remote.ports {
		v.Addresses = append(v.Addresses, AddressView{Name: p.via, URL: p.origin, Via: p.via})
	}
	if c := s.remote.confirm; c != nil && c.answer == "" && now.Before(c.expires) {
		v.Confirm = &ConfirmView{ID: c.id, Number: c.number, Name: c.name, Via: c.via, ExpiresAt: stamp(c.expires)}
	}
}

func noModule() error { return errs.New(errs.NotFound, "未导入远程访问模块") }

// ImportModule takes the file at path as the module, in the place of the one before. It does not start it.
func (s *Server) ImportModule(path string) error {
	if err := s.supported(); err != nil {
		return err
	}
	if s.opt.Path == "" {
		return errs.New(errs.Internal, "找不到当前用户的设置文件夹")
	}
	s.modules.Lock()
	defer s.modules.Unlock()
	if _, err := remotemodule.Inspect(path); err != nil {
		return err // the one that is there goes on
	}
	if err := s.haltModule(); err != nil {
		return err
	}
	info, err := remotemodule.Install(path, s.moduleDir())
	if err != nil {
		return err
	}
	s.mu.Lock()
	before := s.set.Remote
	s.set.Remote = &remoteSet{Sum: info.Sum, Version: info.Version}
	err = s.save()
	if err != nil {
		s.set.Remote = before // whose sum the file does not have: it will not be run
	} else {
		s.log.Infof("手机访问：已导入远程访问模块 %s", info.Version)
	}
	s.mu.Unlock()
	s.opt.Changed()
	return err
}

// haltModule switches the module off and waits until it is gone, so that its file can be replaced.
func (s *Server) haltModule() error {
	s.mu.Lock()
	if s.set.Remote != nil && s.set.Remote.Enabled {
		s.setRemote(func(r *remoteSet) { r.Enabled, r.Public = false, false })
		s.save() // when that fails it is tried again later; what is switched off stays off
	}
	s.mu.Unlock()
	s.wakeRemote()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		running := s.remote.running
		s.mu.Unlock()
		if !running {
			return nil
		}
		if time.Now().After(end) {
			return errs.New(errs.Busy, "远程访问模块仍在运行，请稍后重试")
		}
	}
}

// RemoveModule deletes the module and takes the keys of all phones that came through it away.
func (s *Server) RemoveModule() error {
	if err := s.supported(); err != nil {
		return err
	}
	s.modules.Lock()
	defer s.modules.Unlock()
	s.mu.Lock()
	has := s.set.Remote != nil
	s.mu.Unlock()
	if !has {
		return noModule()
	}
	if err := s.haltModule(); err != nil {
		return err
	}
	if err := remotemodule.Remove(s.moduleDir()); err != nil {
		return err
	}
	s.mu.Lock()
	s.set.Remote = nil
	for _, d := range slices.Clone(s.set.Devices) {
		if d.Via != "" {
			s.set.drop(d.ID)
			s.cut(d.ID, "removed")
		}
	}
	for id, u := range s.removed {
		if u.device.Via != "" {
			delete(s.removed, id)
		}
	}
	err := s.save()
	s.log.Infof("手机访问：已移除远程访问模块")
	s.mu.Unlock()
	s.opt.Changed()
	return err
}

// SetRemote switches the module, and the way from the internet; what is nil stays.
func (s *Server) SetRemote(enabled, public *bool) error {
	if err := s.supported(); err != nil {
		return err
	}
	if enabled == nil && public == nil {
		return errs.New(errs.Usage, "缺少 enabled 或 public")
	}
	s.modules.Lock()
	defer s.modules.Unlock()
	s.mu.Lock()
	before := s.set.Remote
	if before == nil {
		s.mu.Unlock()
		return noModule()
	}
	if before.Changed && (enabled != nil && *enabled || public != nil && *public) {
		s.mu.Unlock()
		return errs.New(errs.NotReady, "远程访问模块的文件已更改，请重新导入")
	}
	s.setRemote(func(r *remoteSet) {
		if enabled != nil {
			r.Enabled = *enabled
		}
		if public != nil {
			r.Public, r.PublicIdle, r.PublicUsed = *public, false, s.now()
		}
		r.Public = r.Public && r.Enabled // switched on again, the internet is asked about again
	})
	now := s.set.Remote
	err := s.save()
	if err != nil {
		// as with everything: nothing is opened that is not on the disk; what is switched off stays off
		s.setRemote(func(r *remoteSet) { r.Enabled, r.Public = r.Enabled && before.Enabled, r.Public && before.Public })
	} else if before.Enabled != now.Enabled || before.Public != now.Public {
		s.log.Infof("手机访问：远程访问 %t，公网 %t", now.Enabled, now.Public)
	}
	s.mu.Unlock()
	s.wakeRemote()
	s.opt.Changed()
	return err
}

// Confirm is the answer to ConfirmView.
func (s *Server) Confirm(id string, allow bool) error {
	if err := s.supported(); err != nil {
		return err
	}
	s.mu.Lock()
	s.expireConfirm(s.now())
	c := s.remote.confirm
	ok := c != nil && c.id == id && c.answer == ""
	if ok {
		c.answer = "refused"
		if allow {
			c.answer = "allowed"
		}
		s.log.Infof("手机访问：远程访问的连接请求：%s", c.answer)
	}
	s.mu.Unlock()
	if !ok {
		return errs.New(errs.NotFound, "这个连接请求已经不在了")
	}
	s.opt.Changed()
	return nil
}

// checkRemote runs with every check: what has run out. The lock is held. It returns whether View is another one now.
func (s *Server) checkRemote(now time.Time) bool {
	changed := s.expireConfirm(now)
	r := s.set.Remote
	if r == nil || !r.Public {
		return changed
	}
	last := r.PublicUsed
	for _, d := range s.set.Devices {
		if d.Via == remotemodule.WayPublic && d.Seen.After(last) {
			last = d.Seen
		}
	}
	if idle := now.Sub(last); idle >= publicIdle || idle < -time.Hour { // or the clock was wrong
		s.setRemote(func(r *remoteSet) { r.Public, r.PublicIdle = false, true })
		s.dirty = true
		s.log.Infof("手机访问：连续 7 天没有手机从公网连接，已关闭公网访问")
		s.wakeRemote()
		return true
	}
	if last.Sub(r.PublicUsed) >= seenEvery {
		s.setRemote(func(r *remoteSet) { r.PublicUsed = last })
		s.dirty = true
	}
	return changed
}

type portKey struct{}

// portOf is the port, or the way of the module, a request came in by.
func portOf(r *http.Request) *port {
	p, _ := r.Context().Value(portKey{}).(*port)
	return p
}

func withPort(r *http.Request, p *port) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), portKey{}, p))
}
