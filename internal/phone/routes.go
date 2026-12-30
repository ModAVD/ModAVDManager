package phone

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"mime"
	"net/http"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"time"

	"modavd/internal/logx"
	"modavd/internal/typing"
)

const (
	csp = "default-src 'none'; img-src 'self' blob: data:; style-src 'self'; script-src 'self'; connect-src 'self'; " +
		"font-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

	maxBody    = 32 << 10
	bodyTime   = 10 * time.Second
	maxSwipeMS = 5000
	inputRate  = 20  // a second, per phone
	touchRate  = 130 // a second, per phone: the fingers on the picture, as they move
	maxFingers = 5
	inputQueue = 4  // on their way at the same time, per phone
	thumbRate  = 20 // small pictures a second, per phone: ten instances, and again at once
	screenRate = 5  // picture streams begun a second, per phone
	maxEdge    = 1600
	maxFPS     = 20
	maxQuality = 85
	minEdge    = 64
)

// routes is everything there is on the phone port. A path or a method that is not here is 404.
func (s *Server) routes() {
	m := http.NewServeMux()
	nothing := func(w http.ResponseWriter, _ *http.Request) { answer(w, refuse(404, "not_found")) }
	m.HandleFunc("/", nothing)
	m.HandleFunc("/p", nothing) // the mux would send it to /p/
	m.HandleFunc("GET /{$}", s.page)
	m.HandleFunc("GET /p/", s.page)
	m.HandleFunc("POST /r/hello", s.hello)
	m.HandleFunc("POST /r/pair", s.pairUp)
	m.HandleFunc("GET /r/state", s.paired(s.state))
	m.HandleFunc("GET /r/events", s.paired(s.events))
	m.HandleFunc("GET /r/instances/{i}/thumb", s.paired(s.thumb))
	m.HandleFunc("GET /r/instances/{i}/screen", s.paired(s.screen))
	m.HandleFunc("POST /r/instances/{i}/start", s.control(s.act(s.opt.Backend.Start)))
	m.HandleFunc("POST /r/instances/{i}/stop", s.control(s.act(s.opt.Backend.Stop)))
	m.HandleFunc("POST /r/instances/{i}/cancel", s.control(s.act(s.opt.Backend.Cancel)))
	m.HandleFunc("POST /r/instances/{i}/input", s.control(s.input))
	s.mux = m
}

// handle is what every request goes through before it is routed. Where the connection comes from has been checked when
// it was accepted (listener).
func (s *Server) handle(p *port, w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	// another web server on this computer is "same site" to the browser, whatever its port: it gets no picture either
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	switch {
	case p.gone.Load():
		answer(w, refuse(403, "closed"))
		return
	case forwarded(r.Header):
		s.mu.Lock()
		s.logSome("forwarded", logx.Warn, "手机访问：拒绝了转发来的请求"+logx.Private(r.RemoteAddr))
		s.mu.Unlock()
		answer(w, refuse(403, "forbidden"))
		return
	case r.Host != p.host:
		answer(w, refuse(403, "forbidden")) // a DNS-rebound name, or a tunnel's
		return
	case r.Method != http.MethodGet && r.Method != http.MethodPost, path.Clean(r.URL.Path) != r.URL.Path:
		answer(w, refuse(404, "not_found"))
		return
	}
	// Browsers send Origin with every POST, and with a GET only from another origin. The picture stream takes the place
	// of another phone, so there a header is asked for that no other origin can send (it would need our consent first).
	origins := r.Header.Values("Origin")
	same := len(origins) == 1 && origins[0] == p.origin
	if len(origins) > 0 && !same || r.Method == http.MethodPost && !same ||
		strings.HasSuffix(r.URL.Path, "/screen") && r.Header.Get("X-ModAVD") != "1" {
		answer(w, refuse(403, "forbidden"))
		return
	}
	r = withPort(r, p)
	if p.via != "" {
		leave, ok := s.enter(r)
		if !ok {
			answer(w, refuse(429, "slow_down"))
			return
		}
		defer leave()
	}
	s.mux.ServeHTTP(w, r)
}

func answer(w http.ResponseWriter, r *Refusal) {
	type body struct {
		Code string `json:"code"`
		Left int    `json:"left,omitempty"`
	}
	reply(w, r.Status, struct {
		Error body `json:"error"`
	}{body{r.Code, r.Left}})
}

func reply(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		status, data = 500, []byte(`{"error":{"code":"internal"}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(append(data, '\n'))
}

// answerError: the Backend has logged what went wrong; the phone only gets a code.
func answerError(w http.ResponseWriter, err error) {
	var r *Refusal
	if !errors.As(err, &r) {
		r = refuse(500, "internal")
	}
	answer(w, r)
}

// read decodes a POST's JSON body into v, which stays as it is when there is no body; false: the answer has been written.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(bodyTime))
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	rc.SetReadDeadline(time.Time{})
	if err == nil && len(data) == 0 {
		return true
	}
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err != nil || len(data) > maxBody || mt != "application/json" || dec.Decode(v) != nil || dec.More() {
		answer(w, refuse(400, "bad_request"))
		return false
	}
	return true
}

// ---- the page ----------------------------------------------------------------------------------------------------

type file struct {
	data  []byte
	ctype string
	etag  string
}

// fileTypes are set here, not read from the Windows registry.
var fileTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".webp":        "image/webp",
	".ico":         "image/x-icon",
	".woff2":       "font/woff2",
	".webmanifest": "application/manifest+json",
}

// loadFiles reads the page. A file of a kind the page has no use for, and anything under dev/, is not served.
func loadFiles(fsys fs.FS) (map[string]*file, error) {
	files := map[string]*file{}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		ctype := fileTypes[strings.ToLower(path.Ext(name))]
		if err != nil || d.IsDir() || ctype == "" || strings.HasPrefix(name, "dev/") {
			return err
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		files[name] = &file{data, ctype, `"` + hex.EncodeToString(sum[:12]) + `"`}
		return nil
	})
	return files, err
}

// page serves "/" (index.html) and "/p/<file>". It needs no key: there is nothing about this computer in it.
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/p/")
	if name == "/" {
		name = "index.html"
	}
	f := s.files[name]
	if f == nil {
		answer(w, refuse(404, "not_found"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.ctype)
	h.Set("Cache-Control", "no-cache") // asked again every time: the page changes with the manager
	h.Set("ETag", f.etag)
	if r.Header.Get("If-None-Match") == f.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(f.data)))
	w.Write(f.data)
}

// ---- getting in --------------------------------------------------------------------------------------------------

func (s *Server) cookieName() string { return "modavd_phone_" + s.set.Cookie } // set once in New

// deviceOf is the paired phone a request belongs to.
func (s *Server) deviceOf(r *http.Request) (device, bool) {
	cookies := r.CookiesNamed(s.cookieName())
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for _, c := range cookies[:min(len(cookies), 4)] {
		if d := s.set.deviceByKey(c.Value); d != nil && !d.over(now) && d.Via == portOf(r).via {
			d.Seen = now
			if own, ok := r.Context().Value(connKey{}).(*conn); ok {
				if old := s.conns.claim(own, d.ID); old != nil {
					old.Close()
				}
			}
			return *d, true
		}
	}
	return device{}, false
}

type deviceHandler func(w http.ResponseWriter, r *http.Request, d device)

// paired lets only phones with a key through.
func (s *Server) paired(next deviceHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, ok := s.deviceOf(r)
		if !ok {
			answer(w, refuse(401, "unpaired"))
			return
		}
		next(w, r, d)
	}
}

// control lets only phones through that may do something.
func (s *Server) control(next deviceHandler) http.HandlerFunc {
	return s.paired(func(w http.ResponseWriter, r *http.Request, d device) {
		if !d.Control {
			answer(w, refuse(403, "view_only"))
			return
		}
		next(w, r, d)
	})
}

func peerOf(r *http.Request) string {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return "?"
	}
	return from.Addr().Unmap().String()
}

func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	if !read(w, r, &struct{}{}) {
		return
	}
	if portOf(r).via != "" {
		answer(w, refuse(403, "scan")) // nobody outside makes a window pop up on the computer
		return
	}
	s.mu.Lock()
	before := s.pair.req
	wait, no := s.pair.ask(s.now())
	asked := no == nil && s.pair.req != before
	if asked {
		s.log.Infof("手机访问：有手机请求连接%s", logx.Private(nameOf(r.UserAgent())+"，"+peerOf(r)))
	}
	s.mu.Unlock()
	if asked {
		s.opt.Changed()
	}
	if no != nil {
		answer(w, no)
		return
	}
	reply(w, 200, struct {
		Wait int `json:"wait_s"`
	}{int(math.Ceil(wait.Seconds()))})
}

type deviceState struct {
	Name    string `json:"name"`
	Control bool   `json:"control"`
	Via     string `json:"via,omitempty"` // mesh or public: it can only view, whatever is set on the computer
}

func (d device) state() deviceState { return deviceState{d.Name, d.Control, d.Via} }

// pairUp trades the codes for a key. A phone that has a key already gets a new one for it: it is the same phone.
func (s *Server) pairUp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Secret string `json:"secret"`
		Code   string `json:"code"`
		Ticket string `json:"ticket"`
	}
	if !read(w, r, &body) {
		return
	}
	if p := portOf(r); p.via != "" {
		s.pairRemote(w, r, p, body.Secret, body.Code, body.Ticket)
		return
	}
	if body.Ticket != "" || (body.Secret == "") == (body.Code == "") {
		answer(w, refuse(400, "bad_request"))
		return
	}
	d, key, no := s.admit(r, body.Secret, body.Code)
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

func (s *Server) admit(r *http.Request, secret, code string) (device, string, *Refusal) {
	old, known := s.deviceOf(r)
	who := logx.Private(nameOf(r.UserAgent()) + "，" + peerOf(r))
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if no := s.pair.try(secret, code, now); no != nil {
		if no.Code == "pair_wrong" {
			s.log.Warnf("手机访问：配对码不正确，还能试 %d 次%s", no.Left, who)
		} else {
			s.logSome("pair "+no.Code, logx.Warn, "手机访问：配对失败（"+no.Code+"）"+who)
		}
		return device{}, "", no
	}
	d, key, no := s.addDevice(r, nameOf(r.UserAgent()), "", old.ID, known)
	if no != nil && no.Code == "pair_full" { // the codes stay good: remove one on the computer and try again
		s.logSome("full", logx.Warn, "手机访问：已经配对了最多的手机，没有再加"+who)
		return device{}, "", no
	}
	s.pair.take()
	return d, key, no
}

// addDevice gives a phone a key; replaces: it is the phone old, which gets a new one. The lock is held.
func (s *Server) addDevice(r *http.Request, name, via, old string, replaces bool) (device, string, *Refusal) {
	now, before := s.now(), s.set.Devices
	if replaces {
		s.set.drop(old)
	}
	if len(s.set.Devices) >= maxDevices {
		s.set.Devices = before
		return device{}, "", refuse(403, "pair_full")
	}
	key, hash := newKey()
	d := device{ID: randomHex(8), Name: s.set.freeName(name), Hash: hash, Paired: now, Seen: now, Control: via == "", Via: via}
	s.set.Devices = append(s.set.Devices[:len(s.set.Devices):len(s.set.Devices)], d)
	if err := s.save(); err != nil {
		s.set.Devices = before
		return device{}, "", refuse(500, "internal")
	}
	if replaces {
		s.cut(old, "removed")
	}
	s.log.Infof("手机访问：配对成功%s", logx.Private(d.Name+"，"+peerOf(r)))
	return d, key, nil
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, key string, d device) {
	life := deviceIdle
	if d.Via != "" {
		life = max(time.Second, d.Paired.Add(remoteLife).Sub(s.now()))
	}
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: key, Path: "/", MaxAge: int(life / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: strings.HasPrefix(portOf(r).origin, "https:")})
}

// renewCookie: the key was used, so it is good for another 30 days.
func (s *Server) renewCookie(w http.ResponseWriter, r *http.Request, d device) {
	for _, c := range r.CookiesNamed(s.cookieName()) {
		if hashKey(c.Value) == d.Hash {
			s.setCookie(w, r, c.Value, d)
			return
		}
	}
}

// ---- the instances -----------------------------------------------------------------------------------------------

type stateBody struct {
	Device    deviceState `json:"device"`
	Instances []Instance  `json:"instances"`
}

func (s *Server) state(w http.ResponseWriter, r *http.Request, d device) {
	list, err := s.opt.Backend.Instances(r.Context())
	if err != nil {
		answerError(w, err)
		return
	}
	s.renewCookie(w, r, d)
	reply(w, 200, stateBody{d.state(), some(list)})
}

func some(list []Instance) []Instance {
	if list == nil {
		return []Instance{}
	}
	return list
}

// index reads {i}; false: the answer has been written.
func index(w http.ResponseWriter, r *http.Request) (int, bool) {
	i := r.PathValue("i")
	if len(i) != 1 || i[0] < '0' || i[0] > '9' {
		answer(w, refuse(404, "not_found"))
		return 0, false
	}
	return int(i[0] - '0'), true
}

// number reads a number of the query, def when it is not there. What is too much becomes the most there is.
func number(r *http.Request, name string, def, least, most int) (int, bool) {
	text := r.URL.Query().Get(name)
	if text == "" {
		return def, true
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 1 {
		return 0, false
	}
	return max(least, min(most, n)), true
}

func (s *Server) thumb(w http.ResponseWriter, r *http.Request, d device) {
	i, ok := index(w, r)
	if !ok {
		return
	}
	edge, ok := number(r, "edge", 480, minEdge, 1024)
	if !ok {
		answer(w, refuse(400, "bad_request"))
		return
	}
	s.mu.Lock()
	ok = s.limitOf(d.ID).thumbs.take(s.now())
	s.mu.Unlock()
	if !ok {
		answer(w, refuse(429, "slow_down"))
		return
	}
	f, err := s.opt.Backend.Thumb(r.Context(), i, edge)
	if err != nil {
		answerError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(f.JPEG)))
	w.Write(f.JPEG)
}

// act answers start, stop and cancel. They have no options: a body with any is refused.
func (s *Server) act(do func(ctx ctx, i int) error) deviceHandler {
	return func(w http.ResponseWriter, r *http.Request, d device) {
		i, ok := index(w, r)
		if !ok || !read(w, r, &struct{}{}) {
			return
		}
		if no := s.allow(d.ID, false); no != nil {
			answer(w, no)
			return
		}
		defer s.release(d.ID)
		if err := do(r.Context(), i); err != nil {
			answerError(w, err)
			return
		}
		what := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
		s.mu.Lock()
		s.logSome(r.URL.Path+" "+d.ID, logx.Info, fmt.Sprintf("手机访问：实例 %d %s%s", i, what, logx.Private(d.Name)))
		s.mu.Unlock()
		reply(w, 202, struct{}{})
	}
}

// limitOf: the lock is held.
func (s *Server) limitOf(id string) *limit {
	l := s.limits[id]
	if l == nil {
		l = &limit{input: bucket{rate: inputRate}, touch: bucket{rate: touchRate}, thumbs: bucket{rate: thumbRate}, screens: bucket{rate: screenRate}}
		s.limits[id] = l
	}
	return l
}

// allow counts one action of a phone; release has to follow when it says yes (nil). It asks again whether the phone may do
// something: that can have been taken away while the request was still coming in.
func (s *Server) allow(id string, touch bool) *Refusal {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch d := s.set.deviceByID(id); {
	case d == nil:
		return refuse(401, "unpaired")
	case !d.Control:
		return refuse(403, "view_only")
	}
	l := s.limitOf(id)
	kind := &l.input
	if touch {
		kind = &l.touch
	}
	if l.waiting >= inputQueue || !kind.take(s.now()) {
		return refuse(429, "slow_down")
	}
	l.waiting++
	return nil
}

func (s *Server) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.limits[id]; l != nil && l.waiting > 0 {
		l.waiting--
	}
}

// input is a tap, a swipe, a key or what is typed. Nothing of it is logged.
func (s *Server) input(w http.ResponseWriter, r *http.Request, d device) {
	i, ok := index(w, r)
	if !ok {
		return
	}
	var body struct {
		Type    string      `json:"type"`
		X       *float64    `json:"x"`
		Y       *float64    `json:"y"`
		ToX     *float64    `json:"to_x"`
		ToY     *float64    `json:"to_y"`
		Layout  string      `json:"layout"`
		MS      int         `json:"ms"`
		Key     string      `json:"key"`
		Text    string      `json:"text"`
		Ops     []typing.Op `json:"ops"`
		Fingers []Finger    `json:"fingers"`
	}
	if !read(w, r, &body) {
		return
	}
	var do func() error
	back, ctx := s.opt.Backend, r.Context()
	matches := s.checkScreen(d.ID, i, body.Layout)
	switch {
	case body.Type == "tap" && inside(body.X, body.Y):
		do = func() error { return back.Tap(ctx, i, *body.X, *body.Y, matches) }
	case body.Type == "swipe" && inside(body.X, body.Y, body.ToX, body.ToY) && body.MS >= 1:
		do = func() error {
			return back.Swipe(ctx, i, *body.X, *body.Y, *body.ToX, *body.ToY, min(body.MS, maxSwipeMS), matches)
		}
	case body.Type == "key" && (body.Key == "back" || body.Key == "home" || body.Key == "recents"):
		do = func() error { return back.Key(ctx, i, body.Key) }
	case body.Type == "text" && typing.Check([]typing.Op{{Text: body.Text}}) == nil: // pages of before 1.10
		do = func() error { return back.Type(ctx, i, []typing.Op{{Text: body.Text}}) }
	case body.Type == "typing" && typing.Check(body.Ops) == nil:
		do = func() error { return back.Type(ctx, i, body.Ops) }
	case body.Type == "touch" && onPicture(body.Fingers):
		do = func() error { return back.Touch(ctx, i, d.ID, body.Fingers, matches) }
	case body.Type == "typing_end":
		do = func() error { back.TypingDone(i); return nil }
	default:
		answer(w, refuse(400, "bad_request"))
		return
	}
	if s.heldByOther(i, d.ID) {
		answer(w, refuse(409, "taken"))
		return
	}
	if no := s.allow(d.ID, body.Type == "touch"); no != nil {
		answer(w, no)
		return
	}
	defer s.release(d.ID)
	if err := do(); err != nil {
		answerError(w, err)
		return
	}
	reply(w, 200, struct {
		OK bool `json:"ok"`
	}{true})
}

// onPicture: not too many fingers, each on the picture and there once. None is all right: they have been lifted.
func onPicture(fingers []Finger) bool {
	seen := map[int64]bool{}
	for _, f := range fingers {
		if seen[f.ID] || !inside(&f.X, &f.Y) {
			return false
		}
		seen[f.ID] = true
	}
	return len(fingers) <= maxFingers
}

// inside: every number is there, finite, and a place on the picture.
func inside(at ...*float64) bool {
	for _, v := range at {
		if v == nil || math.IsNaN(*v) || *v < 0 || *v > 1 {
			return false
		}
	}
	return true
}
