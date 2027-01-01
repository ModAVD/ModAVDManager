package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/phone"
	"modavd/internal/testutil"
	"modavd/internal/typing"
)

const phoneHost = "192.168.1.20:20080"

// phoneListener is a real one on 127.0.0.1 whose connections say they come from a phone in the LAN: no test opens a port
// that another computer could reach.
type phoneListener struct{ net.Listener }

type phoneConn struct{ net.Conn }

func (l phoneListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return phoneConn{c}, nil
}

func (phoneConn) RemoteAddr() net.Addr {
	return net.TCPAddrFromAddrPort(netip.MustParseAddrPort("192.168.1.50:40000"))
}

type handset struct {
	*harness
	addr   atomic.Value // where the phone port really is
	public atomic.Bool  // the network is one Windows has as 公用
	cookie string
	log    *lockedLog
}

type lockedLog struct{ lines chan string }

func newPhoneHarness(t *testing.T) *handset {
	t.Helper()
	p := &handset{log: &lockedLog{make(chan string, 10000)}}
	local := testutil.TempDir(t)
	p.harness = newHarness(t, func(o *Options) {
		o.Log = logx.New(func(_ logx.Level, msg string) { p.log.lines <- msg })
		o.phone = func(opt *phone.Options) {
			opt.Path = filepath.Join(local, "phone.json")
			opt.Adapters = func() ([]phone.Adapter, error) {
				return []phone.Adapter{{Name: "Wi-Fi", Physical: true, Gateway: netip.MustParseAddr("192.168.1.1"), Net: &phone.Network{ID: "net", Name: "Wi-Fi", Public: p.public.Load()},
					Addresses: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}}}, nil
			}
			opt.Listen = func(netip.AddrPort) (net.Listener, error) {
				ln, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					return nil, err
				}
				p.addr.Store(ln.Addr().String())
				return phoneListener{ln}, nil
			}
		}
	})
	p.s.phone.Start()
	t.Cleanup(p.s.phone.Close)
	return p
}

// pair switches the phone port on and lets a phone in, through the endpoints of the manager's page.
func (p *handset) pair() phone.View {
	p.t.Helper()
	expect(p.t, p.do("PUT", "/api/phone", `{"enabled":true}`), 200, nil)
	var v phone.View
	expect(p.t, p.do("POST", "/api/phone/pairing", `{"open":true}`), 200, &v)
	res := p.ask("POST", "/r/pair", `{"secret":"`+v.Pairing.Secret+`"}`)
	defer res.Body.Close()
	if res.StatusCode != 200 || len(res.Cookies()) != 1 {
		p.t.Fatalf("pairing: %d", res.StatusCode)
	}
	p.cookie = res.Cookies()[0].Name + "=" + res.Cookies()[0].Value
	expect(p.t, p.do("GET", "/api/phone", nil), 200, &v)
	return v
}

func (p *handset) ask(method, path, body string) *http.Response {
	p.t.Helper()
	req, err := http.NewRequest(method, "http://"+phoneHost+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != "GET" {
		req.Header.Set("Origin", "http://"+phoneHost)
	}
	req.Header.Set("X-ModAVD", "1")
	req.Header.Set("Cookie", p.cookie)
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", p.addr.Load().(string))
	}}
	res, err := (&http.Client{Transport: tr, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		p.t.Fatalf("%s %s: %v", method, path, err)
	}
	return res
}

func (p *handset) want(status int, code, method, path, body string) string {
	p.t.Helper()
	res := p.ask(method, path, body)
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	var e struct {
		Error struct{ Code string }
	}
	json.Unmarshal(data, &e)
	if res.StatusCode != status || e.Error.Code != code {
		p.t.Fatalf("%s %s: %d %s, want %d %q", method, path, res.StatusCode, data, status, code)
	}
	return string(data)
}

func (p *handset) logged() string {
	var out strings.Builder
	for {
		select {
		case line := <-p.log.lines:
			out.WriteString(line + "\n")
		default:
			return out.String()
		}
	}
}

// Every endpoint of the manager, asked for on the phone port by a phone that is paired and has the manager's own cookie
// too: there is none.
func TestPhonePortHasNoManagerEndpoint(t *testing.T) {
	p := newPhoneHarness(t)
	p.pair()
	p.cookie += "; " + p.s.cookieName() + "=" + testToken
	src, err := os.ReadFile("http.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := routeRE.FindAllStringSubmatch(string(src), -1)
	if len(routes) < 80 {
		t.Fatalf("only %d routes", len(routes))
	}
	fill := strings.NewReplacer("{i}", "3", "{id}", "j1", "{revision}", "1")
	own := map[string]bool{"GET /r/events": true, "POST /r/instances/3/start": true, "POST /r/instances/3/stop": true, "POST /r/instances/3/input": true}
	for _, r := range routes {
		method, path, _ := strings.Cut(r[1], " ")
		path = fill.Replace(path)
		for _, m := range []string{method, "GET", "POST"} {
			p.want(404, "not_found", m, path, "")
			if under := "/r" + strings.TrimPrefix(path, "/api"); !own[m+" "+under] { // nor under the phone's prefix
				p.want(404, "not_found", m, under, "")
			}
		}
	}
	for _, path := range []string{"/?t=" + testToken, "/app.css", "/js/app.js", "/tokens.css", "/p/js/cards.js", "/p/tokens.css"} {
		res := p.ask("GET", path, "")
		res.Body.Close()
		if path[1] == '?' {
			if res.StatusCode != 200 || len(res.Cookies()) != 0 {
				t.Errorf("the manager's login works here: %d %v", res.StatusCode, res.Cookies())
			}
		} else if res.StatusCode != 404 {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}
	if len(p.f.deleted) != 0 || len(p.f.starts) != 0 || len(p.f.created) != 0 {
		t.Fatal("something was done")
	}
}

// The key of one port is worth nothing on the other.
func TestPhoneAndManagerCookiesDoNotMix(t *testing.T) {
	p := newPhoneHarness(t)
	p.pair()
	key := p.cookie
	name, value, _ := strings.Cut(key, "=")
	for _, cookie := range []string{p.s.cookieName() + "=" + testToken, name + "=" + testToken} {
		p.cookie = cookie
		p.want(401, "unpaired", "GET", "/r/state", "")
		p.want(401, "unpaired", "POST", "/r/instances/3/start", "")
	}
	for _, cookie := range []string{key, p.s.cookieName() + "=" + value} {
		expectError(t, p.do("GET", "/api/info", nil, withHeader("Cookie", cookie)), 401, "unauthorized")
		expectError(t, p.do("GET", "/api/phone", nil, withHeader("Cookie", cookie)), 401, "unauthorized")
		expectError(t, p.do("PUT", "/api/phone", `{"enabled":false}`, withHeader("Cookie", cookie)), 401, "unauthorized")
	}
	res := p.do("GET", "/r/state", nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("the phone's endpoint on the manager's port: %d", res.StatusCode)
	}
	expectError(t, p.do("GET", "/api/phone", nil, withHost(phoneHost)), 403, "forbidden")
	expectError(t, p.do("PUT", "/api/phone", `{"enabled":false}`, withHeader("Origin", "http://"+phoneHost)), 403, "forbidden")
}

func TestPhoneEndpoints(t *testing.T) {
	p := newPhoneHarness(t)
	es := p.events()
	var v phone.View
	expect(t, p.do("GET", "/api/phone", nil), 200, &v)
	if v.Enabled || v.Port != 20080 || v.Error != "" || v.Devices == nil {
		t.Fatalf("%+v", v)
	}
	for _, body := range []string{`{}`, `{"public":true}`} {
		expectError(t, p.do("PUT", "/api/phone", body), 400, errs.Usage)
	}
	expectError(t, p.do("PUT", "/api/phone", `{"port":80}`), 400, errs.InvalidArgument)
	expectError(t, p.do("PUT", "/api/phone", `{"port":"20080"}`), 400, errs.InvalidArgument)
	expectError(t, p.do("POST", "/api/phone/pairing", `{}`), 400, errs.Usage)
	expectError(t, p.do("POST", "/api/phone/pairing", `{"open":false,"renew":true}`), 400, errs.Usage)
	expectError(t, p.do("POST", "/api/phone/request/nothing/refuse", nil), 404, errs.NotFound)

	v = p.pair()
	if !v.Listening || len(v.Addresses) != 1 || v.Addresses[0].URL != "http://"+phoneHost || len(v.Devices) != 1 || !v.Devices[0].Control {
		t.Fatalf("%+v", v)
	}
	waitFor(es, "phone", func(v phone.View) bool { return len(v.Devices) == 1 })
	id := v.Devices[0].ID
	expectError(t, p.do("PATCH", "/api/phone/devices/"+id, `{}`), 400, errs.Usage)
	expect(t, p.do("PATCH", "/api/phone/devices/"+id, `{"control":false}`), 200, &v)
	if v.Devices[0].Control {
		t.Fatalf("%+v", v.Devices)
	}
	p.want(403, "view_only", "POST", "/r/instances/3/start", "")
	waitFor(es, "phone", func(v phone.View) bool { return len(v.Devices) == 1 && !v.Devices[0].Control })

	expect(t, p.do("DELETE", "/api/phone/devices/"+id, nil), 200, &v)
	if len(v.Devices) != 0 {
		t.Fatalf("%+v", v.Devices)
	}
	p.want(401, "unpaired", "GET", "/r/state", "")
	expect(t, p.do("POST", "/api/phone/devices/"+id+"/restore", nil), 200, nil)
	p.want(200, "", "GET", "/r/state", "")
	expectError(t, p.do("DELETE", "/api/phone/devices/nobody", nil), 404, errs.NotFound)
	expectError(t, p.do("POST", "/api/phone/devices/nobody/restore", nil), 404, errs.NotFound)

	p.want(200, "", "POST", "/r/hello", "")
	expect(t, p.do("GET", "/api/phone", nil), 200, &v)
	var after phone.View
	expect(t, p.do("POST", "/api/phone/request/"+v.Request.ID+"/refuse", nil), 200, &after)
	if after.Request != nil {
		t.Fatalf("%+v", after.Request)
	}
}

func TestPhoneNetworkEndpoint(t *testing.T) {
	p := newPhoneHarness(t)
	p.public.Store(true)
	var v phone.View
	expect(t, p.do("PUT", "/api/phone", `{"enabled":true}`), 200, &v)
	if v.Listening || v.Error != "public_network" || len(v.Networks) != 1 {
		t.Fatalf("%+v", v)
	}
	id := v.Networks[0].ID
	expectError(t, p.do("POST", "/api/phone/network", `{"id":"`+id+`"}`), 400, errs.Usage)
	expectError(t, p.do("POST", "/api/phone/network", `{"id":"x","allow":true}`), 400, errs.InvalidArgument)
	expectError(t, p.do("POST", "/api/phone/network", `{"id":"0123456789abcdef","allow":true}`), 404, errs.NotFound)
	expect(t, p.do("POST", "/api/phone/network", `{"id":"`+id+`","allow":true}`), 200, &v)
	if !v.Listening || v.Error != "" || v.Networks[0].State != "allowed" {
		t.Fatalf("%+v", v)
	}
	expect(t, p.do("POST", "/api/phone/network", `{"id":"`+id+`","allow":false}`), 200, &v)
	if v.Listening || v.Error != "public_network" {
		t.Fatalf("%+v", v)
	}
}

// What a phone reads about the instances has nothing in it but what is listed here.
func TestPhoneStateIsAWhitelist(t *testing.T) {
	p := newPhoneHarness(t)
	in, _ := p.f.get(3)
	in.Title, in.Path, in.CreationError, in.CreationLog = "main", `C:\Users\<user>\avd`, `failed at C:\x`, `C:\x\log.txt`
	p.f.mu.Lock()
	p.f.instances[3] = in
	p.f.mu.Unlock()
	p.f.put(4, emu.StatusOnline)
	p.pair()
	got := strings.TrimSpace(p.want(200, "", "GET", "/r/state", ""))
	want := `{"device":{"name":"Browser","control":true},"instances":[{"index":3,"title":"main","state":"off","portrait":false,"note":""},` +
		`{"index":4,"title":"mas_4","state":"on","portrait":false,"note":"","no_text":"ime_unavailable"}]}`
	if got != want {
		t.Fatalf("%s\nwant %s", got, want)
	}
}

func TestPhoneStates(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 1, 0, time.UTC)
	job := func(kind, state string, p *jobProgress) jobView {
		return jobView{Index: 3, Kind: kind, State: state, CreatedAt: "2026-12-23T12:00:00Z", Progress: p}
	}
	online := emu.InstanceInfo{Status: emu.StatusOnline, Running: true, Booted: true}
	offline := emu.InstanceInfo{Status: emu.StatusOffline}
	for _, tc := range []struct {
		name string
		in   emu.InstanceInfo
		jobs []jobView // newest first
		no   bool      // cannot be booted
		want string
	}{
		{"off", offline, nil, false, `off`},
		{"on", online, nil, false, `on`},
		{"on, though it could not be booted again", online, nil, true, `on`},
		{"cannot be booted", offline, nil, true, `blocked`},
		{"unknown", emu.InstanceInfo{Status: "strange"}, nil, false, `blocked`},
		{"boot failed", offline, []jobView{job(kindStart, stateFailed, nil)}, false, `fail`},
		{"boot failed, cannot again", offline, []jobView{job(kindStart, stateFailed, nil)}, true, `blocked`},
		{"boot failed long ago", offline, []jobView{job(kindStop, stateDone, nil), job(kindStart, stateFailed, nil)}, false, `off`},
		{"boot canceled", offline, []jobView{job(kindStart, stateCanceled, nil)}, false, `off`},
		{"another instance's failure", offline, []jobView{{Index: 4, Kind: kindStart, State: stateFailed}}, false, `off`},
		{"waiting to shut down", online, []jobView{job(kindStop, stateRunning, &jobProgress{Step: "grace", Total: 1000})}, false, `grace {"left_s":2}`},
		{"shutting down", online, []jobView{job(kindStop, stateRunning, &jobProgress{Step: "stop", Total: 1000})}, false, `stop {}`},
		{"shutting down by itself", emu.InstanceInfo{Status: emu.StatusOnline, Busy: "stopping"}, nil, false, `stop {}`},
		{"a boot begins", offline, []jobView{job(kindStart, stateRunning, nil)}, false, `boot {"step":"boot1"}`},
		{"booting", offline, []jobView{job(kindStart, stateRunning, &jobProgress{Step: "boot", Done: 425, Total: 1000})}, false, `boot {"step":"boot2","share":0.42}`},
		{"setting up", online, []jobView{job(kindStart, stateRunning, &jobProgress{Step: "tune", Done: 700, Total: 1000})}, false, `boot {"step":"boot3","share":0.7}`},
		{"booted by the command line", emu.InstanceInfo{Status: emu.StatusStarting, BootProgress: 50}, nil, false, `boot {"step":"boot1","share":0.05}`},
		{"the bridge restarts it", emu.InstanceInfo{Status: emu.StatusOffline, Busy: "bridging"}, nil, false, `boot {"step":"boot1"}`},
		{"queued", offline, []jobView{job(kindCreate, stateRunning, &jobProgress{Step: "queued", Total: 1000})}, false, `create {"step":"new1","share":0}`},
		{"creating", emu.InstanceInfo{Status: emu.StatusCreating}, []jobView{job(kindCreate, stateRunning,
			&jobProgress{Step: "boot", Done: 100, Total: 1000, CreateETA: contract.CreateETA{EndMS: now.UnixMilli() + 60_000, TotalMS: 100_000}})}, false,
			`create {"step":"new2","share":0.4,"left_s":60}`},
		{"created by the command line", emu.InstanceInfo{Status: emu.StatusCreating, CreationProgress: 80}, nil, false, `create {"step":"new3","share":0.8}`},
		{"creation failed", emu.InstanceInfo{Status: emu.StatusCreateFailed, CreationError: `C:\x`}, nil, false, `half`},
		{"being copied", offline, []jobView{job(kindClone, stateRunning, nil)}, true, `blocked`},
		{"being exported", emu.InstanceInfo{Status: emu.StatusOffline, Busy: "bridging"}, []jobView{job(kindInstanceExport, stateRunning, nil)}, true, `blocked`},
		{"its root is changed", online, []jobView{job(kindAppRoot, stateRunning, nil)}, false, `blocked`},
		{"a game is imported", online, []jobView{job(kindGameImport, stateRunning, nil)}, false, `on`},
	} {
		tc.in.Index = 3
		out := phoneInstance(tc.in, tc.jobs, !tc.no, now)
		got := out.State
		if out.Progress != nil {
			data, _ := json.Marshal(out.Progress)
			got += " " + string(data)
		}
		if got != tc.want || out.Note != "" {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

// TestPhoneNoText: a phone knows before it types that a running instance takes no text, by the code typing would get.
func TestPhoneNoText(t *testing.T) {
	on := emu.InstanceInfo{Status: emu.StatusOnline, Running: true, Booted: true, Engine: "next"}
	window, classic, off := on, on, on
	window.Window = true
	classic.Engine = ""
	off.Status, off.Window = emu.StatusOffline, true
	for name, tc := range map[string]struct {
		in   emu.InstanceInfo
		want string
	}{"no window": {on, ""}, "window": {window, ""}, "Android 14": {classic, "ime_unavailable"}, "off": {off, ""}} {
		if got := phoneInstance(tc.in, nil, true, time.Now()).NoText; got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestPhoneBootable(t *testing.T) {
	h := newHarness(t, nil)
	in, _ := h.f.get(3)
	if !h.s.phoneBootable(in) {
		t.Fatal("not bootable")
	}
	for name, change := range map[string]func(*emu.InstanceInfo){
		"old image": func(in *emu.InstanceInfo) { in.LegacyNextImage = true },
		"bridge":    func(in *emu.InstanceInfo) { in.BridgeRecovery = true },
		"engine":    func(in *emu.InstanceInfo) { in.EngineCaps = &emu.EngineCaps{Known: true} },
	} {
		broken := in
		change(&broken)
		if h.s.phoneBootable(broken) {
			t.Errorf("%s: bootable", name)
		}
	}
	again := in
	again.BridgeRecovery, again.BridgeRetry = true, true
	if !h.s.phoneBootable(again) {
		t.Error("a bridge that can be tried again")
	}
	var res emu.CheckResult
	json.Unmarshal([]byte(`{"engine_checks":[{"kind":"next","ready":false,"missing":["system-image"]},{"kind":"classic","ready":true}]}`), &res)
	h.s.check.res = &res
	next := in
	next.Engine = "next"
	if h.s.phoneBootable(next) || !h.s.phoneBootable(in) {
		t.Error("the check of the instance's own engine decides")
	}
}

func TestPhoneStartStopCancel(t *testing.T) {
	p := newPhoneHarness(t)
	grace := stopGrace
	stopGrace = 300 * time.Millisecond
	defer func() { stopGrace = grace }()
	p.pair()
	jobs := func() []jobView { return p.s.listJobs() }
	p.want(409, "busy", "POST", "/r/instances/3/stop", "")
	p.want(409, "busy", "POST", "/r/instances/3/cancel", "")
	p.want(404, "not_found", "POST", "/r/instances/7/start", "")
	p.want(404, "not_found", "POST", "/r/instances/5/start", "")

	p.f.startGate = make(chan struct{})
	p.want(202, "", "POST", "/r/instances/3/start", "")
	p.waitJob(jobs()[0].ID, func(jobView) bool { p.f.mu.Lock(); defer p.f.mu.Unlock(); return len(p.f.starts) == 1 })
	p.f.mu.Lock()
	opt := p.f.starts[0]
	p.f.mu.Unlock()
	if opt.Window || !opt.Headless || opt.Launch != nil || opt.Game {
		t.Fatalf("%+v", opt)
	}
	p.want(409, "busy", "POST", "/r/instances/3/start", "")
	p.want(409, "busy", "POST", "/r/instances/3/stop", "")
	p.want(202, "", "POST", "/r/instances/3/cancel", "") // a boot ends by a normal shutdown
	p.waitJob(jobs()[0].ID, stateIs(stateDone))
	p.f.mu.Lock()
	stopped := slices.Clone(p.f.stops)
	p.f.mu.Unlock()
	if len(stopped) != 1 || stopped[0].Force || stopped[0].CancelCreate {
		t.Fatalf("%+v", stopped)
	}

	p.f.put(4, emu.StatusOnline)
	p.s.hub.dropCached()
	p.want(202, "", "POST", "/r/instances/4/stop", "")
	first := jobs()[0]
	if first.Kind != kindStop || first.Progress == nil || first.Progress.Step != "grace" {
		t.Fatalf("%+v", first)
	}
	p.want(202, "", "POST", "/r/instances/4/cancel", "")
	p.waitJob(first.ID, stateIs(stateCanceled))
	p.f.mu.Lock()
	if len(p.f.stops) != 1 {
		t.Error("shut down although it was taken back")
	}
	p.f.mu.Unlock()
	p.want(202, "", "POST", "/r/instances/4/stop", "")
	p.waitJob(jobs()[0].ID, stateIs(stateDone))
	p.f.mu.Lock()
	if n := len(p.f.stops); n != 2 || p.f.stops[1].Force || p.f.stops[1].CancelCreate {
		t.Errorf("%+v", p.f.stops)
	}
	p.f.mu.Unlock()

	// what has to be done at the computer
	p.s.hub.dropCached()
	in, _ := p.f.get(4)
	in.LegacyNextImage = true
	p.f.mu.Lock()
	p.f.instances[4] = in
	p.f.mu.Unlock()
	p.want(409, "blocked", "POST", "/r/instances/4/start", "")
	p.f.put(4, emu.StatusCreateFailed)
	p.s.hub.dropCached()
	p.want(409, "blocked", "POST", "/r/instances/4/start", "")
}

// screenOf gives instance 3 a picture of 8 × 4 pixels, red on the left half and blue on the right, turned by angle.
func screenOf(h *harness, angle displayRotation) *atomic.Uint32 {
	h.f.put(3, emu.StatusOnline)
	h.s.hub.dropCached()
	h.s.readDisplayRotation = func(ctx context.Context, _ int, _ string, set func(displayRotation)) { set(angle); <-ctx.Done() }
	number := &atomic.Uint32{}
	number.Store(1)
	pixels := bytes.Repeat(append(bytes.Repeat([]byte{0, 0, 255, 0}, 4), bytes.Repeat([]byte{255, 0, 0, 0}, 4)...), 4)
	h.s.frame = func(_, _ string, _ uint32, skip func(sharedFrame) bool) (sharedFrame, error) {
		f := sharedFrame{width: 8, height: 4, stride: 32, number: number.Load(), timestamp: 7}
		if skip != nil && skip(f) {
			return f, nil
		}
		f.pixels = bytes.Clone(pixels)
		return f, nil
	}
	return number
}

func TestPhoneFrame(t *testing.T) {
	h := newHarness(t, nil)
	number := screenOf(h, rotation0)
	b := phoneBackend{h.s}
	f, err := b.Frame(t.Context(), 3, 1280, 75, "")
	for deadline := time.Now().Add(time.Second); err == nil && f.Layout == "" && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
		f, err = b.Frame(t.Context(), 3, 1280, 75, "")
	}
	if err != nil || f.Width != 8 || f.Height != 4 || f.ID == "" || f.Layout == "" {
		t.Fatalf("%+v %v", f, err)
	}
	img, err := jpeg.Decode(bytes.NewReader(f.JPEG))
	if err != nil || img.Bounds().Dx() != 8 {
		t.Fatalf("%v", err)
	}
	if red, _, blue, _ := img.At(0, 0).RGBA(); red < blue {
		t.Error("the colours are mixed up")
	}
	same, err := b.Frame(t.Context(), 3, 1280, 75, f.ID)
	if err != nil || same.JPEG != nil || same.ID != f.ID {
		t.Fatalf("%+v %v", same, err)
	}
	number.Add(1)
	if f, err = b.Frame(t.Context(), 3, 4, 75, f.ID); err != nil || f.Width != 4 || f.Height != 2 {
		t.Fatalf("%dx%d %v", f.Width, f.Height, err)
	}

	h.s.frame = func(string, string, uint32, func(sharedFrame) bool) (sharedFrame, error) {
		return sharedFrame{}, errors.New("no")
	}
	var known *phone.Refusal
	if _, err = b.Frame(t.Context(), 3, 1280, 75, ""); err == nil || errors.As(err, &known) {
		t.Fatalf("%v", err)
	}
	h.f.put(3, emu.StatusOffline)
	h.s.hub.dropCached()
	if _, err = b.Frame(t.Context(), 3, 1280, 75, ""); !errors.As(err, &known) || known.Code != "off" {
		t.Fatalf("%v", err)
	}
	if _, err = b.Frame(t.Context(), 5, 1280, 75, ""); !errors.As(err, &known) || known.Code != "not_found" {
		t.Fatalf("%v", err)
	}
}

// The small pictures of several phones are one picture, made once a second at most.
func TestPhoneThumb(t *testing.T) {
	p := newPhoneHarness(t)
	number := screenOf(p.harness, rotation0)
	p.pair()
	res := p.ask("GET", "/r/instances/3/thumb?edge=480", "")
	data, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil || res.Header.Get("Content-Type") != "image/jpeg" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%v %v", err, res.Header)
	}
	reads := atomic.Int32{}
	frame := p.s.frame
	p.s.frame = func(a, b string, f uint32, skip func(sharedFrame) bool) (sharedFrame, error) {
		reads.Add(1)
		return frame(a, b, f, skip)
	}
	b := phoneBackend{p.s}
	for range 20 {
		number.Add(1)
		if _, err := b.Thumb(t.Context(), 3, 480); err != nil {
			t.Fatal(err)
		}
	}
	if n := reads.Load(); n > 2 {
		t.Fatalf("%d captures", n)
	}
	p.want(409, "off", "GET", "/r/instances/4/thumb", "")
	p.want(404, "not_found", "GET", "/r/instances/7/thumb", "")
}

func (p *handset) openPicture() io.ReadCloser {
	p.t.Helper()
	res := p.ask("GET", "/r/instances/3/screen?layout=1", "")
	p.t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != 200 {
		p.t.Fatalf("screen: %d", res.StatusCode)
	}
	return res.Body
}

// Read the actual public wire format, including the JPEG following the size.
func readLayout(t *testing.T, stream io.Reader) string {
	t.Helper()
	var size struct{ Layout string }
	for {
		var h [5]byte
		if _, err := io.ReadFull(stream, h[:]); err != nil {
			t.Fatal(err)
		}
		n := binary.BigEndian.Uint32(h[:4])
		if n > 1<<20 {
			t.Fatalf("unexpected message size %d", n)
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(stream, b); err != nil {
			t.Fatal(err)
		}
		switch h[4] {
		case 1:
			if err := json.Unmarshal(b, &size); err != nil {
				t.Fatal(err)
			}
		case 2:
			if size.Layout != "" {
				return size.Layout
			}
		case 3:
			t.Fatalf("stream ended: %s", b)
		}
	}
}

func TestPhoneInput(t *testing.T) {
	for _, tc := range []struct {
		angle displayRotation
		want  []string
	}{
		{rotation0, []string{"input tap 4 2", "input tap 7 3", "input swipe 0 0 7 1 200", "input keyevent KEYCODE_BACK"}},
		{rotation270, []string{"input tap 2 4", "input tap 3 7", "input swipe 0 0 3 2 200", "input keyevent KEYCODE_BACK"}},
	} {
		t.Run(fmt.Sprint(tc.angle), func(t *testing.T) {
			p := newPhoneHarness(t)
			screenOf(p.harness, tc.angle)
			p.pair()
			layout := readLayout(t, p.openPicture())
			for _, body := range []string{`{"type":"tap","x":0.5,"y":0.5}`, `{"type":"tap","x":1,"y":1}`,
				`{"type":"swipe","x":0,"y":0,"to_x":0.99,"to_y":0.3,"ms":200}`, `{"type":"key","key":"back"}`} {
				if !strings.Contains(body, `"key"`) {
					body = strings.TrimSuffix(body, "}") + `,"layout":"` + layout + `"}`
				}
				p.want(200, "", "POST", "/r/instances/3/input", body)
			}
			p.f.mu.Lock()
			defer p.f.mu.Unlock()
			if !slices.Equal(p.f.shells, tc.want) {
				t.Fatalf("%q, want %q", p.f.shells, tc.want)
			}
		})
	}
}

func TestPhoneInputRefused(t *testing.T) {
	p := newPhoneHarness(t)
	p.pair()
	const tap = `{"type":"tap","x":0.5,"y":0.5}`
	p.want(409, "off", "POST", "/r/instances/3/input", tap)
	p.want(409, "off", "POST", "/r/instances/3/input", `{"type":"text","text":"x"}`)
	p.want(404, "not_found", "POST", "/r/instances/7/input", tap)
	screenOf(p.harness, rotation0)
	layout := readLayout(t, p.openPicture())
	validTap := fmt.Sprintf(`{"type":"tap","x":0.5,"y":0.5,"layout":%q}`, layout)
	p.f.shellCode, p.f.shellOut = 1, `error in C:\secret place`
	if body := p.want(500, "internal", "POST", "/r/instances/3/input", validTap); strings.Contains(body, "secret") {
		t.Fatal(body)
	}
	p.s.handingOff.Store(true) // an update is being put in
	p.want(409, "busy", "POST", "/r/instances/3/input", tap)
	p.want(409, "busy", "POST", "/r/instances/3/input", `{"type":"text","text":"x"}`)
}

func TestPhoneInputRequiresThePaintedLayout(t *testing.T) {
	p := newPhoneHarness(t)
	number := screenOf(p.harness, rotation0)
	p.pair()
	observed := make(chan func(displayRotation), 1)
	p.s.readDisplayRotation = func(ctx context.Context, _ int, _ string, set func(displayRotation)) {
		set(rotation0)
		observed <- set
		<-ctx.Done()
	}
	first := p.openPicture()
	layout := readLayout(t, first)
	set := <-observed
	const path = "/r/instances/3/input"
	tap := func(tag string) string { return fmt.Sprintf(`{"type":"tap","x":0.875,"y":0.25,"layout":%q}`, tag) }
	stale := func(tag string) { t.Helper(); p.want(409, "stale_screen", "POST", path, tap(tag)) }
	p.want(409, "stale_screen", "POST", path, `{"type":"tap","x":0.875,"y":0.25}`)
	number.Add(1) // an ordinary animation frame is still the same layout
	p.want(200, "", "POST", path, tap(layout))
	set(rotationPending)
	stale(layout)
	frame, err := (phoneBackend{s: p.s}).Frame(t.Context(), 3, 720, 75, "last")
	if err != nil || frame.JPEG != nil || frame.ID != "last" {
		t.Fatalf("replaced the phone picture during a fixed rotation: %v, %q", err, frame.ID)
	}
	set(rotation180) // dimensions do not change
	stale(layout)
	half := readLayout(t, first)
	if half == layout {
		t.Fatal("half turn reused a layout")
	}
	set(rotation90)
	p.want(409, "stale_screen", "POST", path, fmt.Sprintf(`{"type":"swipe","x":0,"y":0,"to_x":1,"to_y":1,"ms":150,"layout":%q}`, half))
	set(rotation0) // A -> B -> A can reuse the very same pixels and frame number
	stale(layout)
	for next := readLayout(t, first); ; next = readLayout(t, first) {
		if next == layout || next == half {
			t.Fatal("repeated an obsolete layout")
		}
		// An intermediate portrait frame might already be in flight.
		body := p.ask("POST", path, tap(next))
		body.Body.Close()
		if body.StatusCode == 409 {
			continue
		}
		if body.StatusCode != 200 {
			t.Fatalf("fresh tap: %d", body.StatusCode)
		}
		layout = next
		break
	}
	second := p.openPicture()
	fresh := readLayout(t, second)
	stale(layout) // same phone and angle, superseded stream
	p.want(200, "", "POST", path, tap(fresh))
	p.want(200, "", "POST", path, `{"type":"key","key":"back"}`)
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	if !slices.Equal(p.f.shells, []string{"input tap 7 1", "input tap 7 1", "input tap 7 1", "input keyevent KEYCODE_BACK"}) {
		t.Fatalf("unexpected input: %q", p.f.shells)
	}
}

func TestLivePreviewRejectsOldLayout(t *testing.T) {
	h := newHarness(t, nil)
	number := screenOf(h, rotation0)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.s.shots.mu.Lock()
	e := h.s.shots.entry(3)
	e.rotation = &shotRotation{ctx: ctx, cancel: cancel, known: true, angle: rotation0}
	e.invalidateShotRotation()
	h.s.shots.mu.Unlock()
	snap := func(after string) (string, string) {
		t.Helper()
		resp := h.do("GET", "/api/instances/3/screenshot?format=rgba&after="+after, nil)
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("capture: %v", resp.StatusCode)
		}
		return resp.Header.Get("X-Shot-Layout"), resp.Header.Get("X-Shot-Frame")
	}
	layout, id := snap("")
	if layout == "" {
		t.Fatal("no layout")
	}
	body := fmt.Sprintf(`{"type":"tap","x":2,"y":3,"layout":%q}`, layout)
	swipe := fmt.Sprintf(`{"type":"swipe","x":2,"y":3,"to_x":3,"to_y":1,"ms":180,"layout":%q}`, layout)
	number.Add(1)
	same, newID := snap(id)
	if same != layout || newID == id {
		t.Fatalf("ordinary frame changed layout or reused id: %s %s", same, newID)
	}
	expect(t, h.do("POST", "/api/instances/3/input", body), 200, nil)
	expect(t, h.do("POST", "/api/instances/3/input", swipe), 200, nil)
	h.s.shots.mu.Lock()
	e.rotation.angle, e.rotation.known = rotationPending, false
	e.invalidateShotRotation()
	h.s.shots.mu.Unlock()
	expect(t, h.do("GET", "/api/instances/3/screenshot?format=rgba&after="+newID, nil), 204, nil)
	expectError(t, h.do("POST", "/api/instances/3/input", body), 409, errs.Busy)
	expectError(t, h.do("POST", "/api/instances/3/input", swipe), 409, errs.Busy)
	h.s.shots.mu.Lock()
	e.rotation.known = true
	e.rotation.angle = rotation180
	e.invalidateShotRotation()
	e.rotation.angle = rotation0
	e.invalidateShotRotation()
	h.s.shots.mu.Unlock()
	expectError(t, h.do("POST", "/api/instances/3/input", body), 409, errs.Busy)
	expectError(t, h.do("POST", "/api/instances/3/input", swipe), 409, errs.Busy)
	newLayout, after := snap(newID)
	if newLayout == layout || after == newID {
		t.Fatal("an old picture survived the round trip")
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if !slices.Equal(h.f.shells, []string{"input tap 2 3", "input swipe 2 3 3 1 180"}) {
		t.Fatalf("stale gesture escaped: %v", h.f.shells)
	}
}

// Nothing a phone can ask for writes a line every time it asks.
func TestPhoneCannotFillTheLog(t *testing.T) {
	p := newPhoneHarness(t)
	p.f.put(4, emu.StatusOnline)
	b := phoneBackend{p.s}
	calls := map[string]func() error{
		"no such instance": func() error { _, err := b.Frame(t.Context(), 9, 1280, 75, ""); return err },
		"off":              func() error { _, err := b.Frame(t.Context(), 3, 1280, 75, ""); return err },
		"start of nothing": func() error { return b.Start(t.Context(), 9) },
		"key, off":         func() error { return b.Key(t.Context(), 3, "home") },
		"text, no IME":     func() error { return b.Type(t.Context(), 4, []typing.Op{{Text: "x"}}) },
		"key fails":        func() error { return b.Key(t.Context(), 4, "home") },
		"no picture":       func() error { _, err := b.Frame(t.Context(), 4, 1280, 75, ""); return err },
	}
	p.f.mu.Lock()
	in := p.f.instances[4]
	in.Engine, p.f.typeErr, p.f.shellErr = "next", errors.New("no IME"), errors.New("adb is gone")
	p.f.instances[4] = in
	p.f.mu.Unlock()
	p.s.frame = func(string, string, uint32, func(sharedFrame) bool) (sharedFrame, error) {
		return sharedFrame{}, errors.New("no picture")
	}
	p.logged()
	for name, call := range calls {
		for range 50 {
			if call() == nil {
				t.Fatalf("%s: no error", name)
			}
		}
		if log := p.logged(); strings.Count(log, "\n") > 2 {
			t.Errorf("%s: %d lines\n%.500s", name, strings.Count(log, "\n"), log)
		}
	}
	p.f.mu.Lock()
	p.f.shellErr = nil
	p.f.mu.Unlock()
	if p.s.phoneLogs.may("操作", 4) || !p.s.phoneLogs.may("操作", 5) {
		t.Error("each instance and kind for itself")
	}
}

func TestPhoneText(t *testing.T) {
	p := newPhoneHarness(t)
	p.pair()
	const secret = "秘密 password 😀"
	const text = `{"type":"text","text":"` + secret + `"}`
	set := func(engine string, window bool, err error) {
		p.f.put(3, emu.StatusOnline)
		p.f.mu.Lock()
		in := p.f.instances[3]
		in.Engine, in.Window = engine, window
		p.f.instances[3], p.f.typeErr = in, err
		p.f.mu.Unlock()
		p.s.hub.dropCached()
	}
	set("", false, nil)
	p.want(409, "ime_unavailable", "POST", "/r/instances/3/input", text)
	if len(p.f.typed) != 0 {
		t.Fatalf("%v", p.f.typed)
	}
	set("next", false, nil)
	p.want(200, "", "POST", "/r/instances/3/input", text)
	set("next", true, nil) // the window shares the IME
	p.want(200, "", "POST", "/r/instances/3/input", text)
	if !slices.Equal(p.f.typed, []string{"3 " + secret, "3 " + secret}) || len(p.f.shells) != 0 {
		t.Fatalf("%q, commands %q", p.f.typed, p.f.shells)
	}
	for reason, code := range map[string]string{emu.TypeNoField: "no_field", emu.TypeInUse: "ime_window", "": "ime_unavailable"} {
		set("next", false, errs.WithDetail(errs.New(errs.Busy, "no"), errs.Reason, reason))
		p.want(409, code, "POST", "/r/instances/3/input", text)
	}
	if log := p.logged(); strings.Contains(log, "password") || strings.Contains(log, "秘密") {
		t.Fatalf("the text is in the log:\n%s", log)
	}
}

// The phones are told what the poll finds, also while no page of the manager is open.
func TestPhonePollsWithoutAPage(t *testing.T) {
	p := newPhoneHarness(t)
	p.pair()
	res := p.ask("GET", "/r/events", "")
	defer res.Body.Close()
	time.Sleep(50 * time.Millisecond)
	p.f.put(3, emu.StatusOnline)
	buf, seen := make([]byte, 64<<10), ""
	for !strings.Contains(seen, `"state":"on"`) {
		n, err := res.Body.Read(buf)
		if err != nil {
			t.Fatalf("%v after %s", err, seen)
		}
		seen += string(buf[:n])
	}
	if p.s.hub.count() != 0 {
		t.Fatal("a page is open")
	}
	expect(t, p.do("PUT", "/api/phone", `{"enabled":false}`), 200, nil)
	rest, _ := io.ReadAll(res.Body)
	if !strings.HasSuffix(string(rest), "event: bye\ndata: {\"why\":\"off\"}\n\n") {
		t.Fatalf("%q", rest)
	}
	if p.s.phone.Watching() {
		t.Fatal("still polling for it")
	}
}

// With 手机访问 on the manager stays without a window, a page or a tray icon, until it is told to go or it is switched off.
func TestPhoneKeepsTheManager(t *testing.T) {
	p := newPhoneHarness(t)
	s := p.s
	s.exitEvery, s.idleExit, s.closeGrace = 5*time.Millisecond, 20*time.Millisecond, 5*time.Millisecond
	expect(t, p.do("PUT", "/api/phone", `{"enabled":true}`), 200, nil)
	closed := make(chan struct{})
	close(closed)
	done := make(chan struct{})
	go func() {
		s.waitForExit(t.Context(), &Window{Edge: true, Started: time.Now().Add(-time.Minute), Done: closed})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("it left while phones may connect")
	case <-time.After(300 * time.Millisecond):
	}
	expect(t, p.do("PUT", "/api/phone", `{"enabled":false}`), 200, nil)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it stays after it was switched off")
	}
}

// The export worker holds the same clone transaction locks as a copy. While
// qemu is down the actual Info projection reports Busy=bridging, not a boot.
// Drive the desktop archive job and the paired phone's real loopback HTTP
// endpoints, substituting just the long-running archive worker/instance status.
func TestPhoneExportBlocksPowerActions(t *testing.T) {
	p := newPhoneHarness(t)
	p.pair()
	calls := make(chan archiveCall, 1)
	newBackend := p.s.newBackend
	p.s.newBackend = func(l *logx.Logger) backend {
		return archiveHTTPProbe{backend: newBackend(l), calls: calls}
	}
	state := func() phone.Instance {
		var out struct{ Instances []phone.Instance }
		if err := json.Unmarshal([]byte(p.want(200, "", "GET", "/r/state", "")), &out); err != nil {
			t.Fatal(err)
		}
		for _, in := range out.Instances {
			if in.Index == 3 {
				return in
			}
		}
		t.Fatal("instance 3 missing")
		return phone.Instance{}
	}
	if got := state(); got.State != "off" {
		t.Fatalf("before export: %+v", got)
	}

	// POST via the existing desktop archive API and wait for its worker.
	path := filepath.Join(testutil.TempDir(t), "phone-export-fixture.modavd")
	body, _ := json.Marshal(map[string]string{"path": path})
	var ex jobView
	expect(t, p.do("POST", "/api/instances/3/export", string(body)), http.StatusAccepted, &ex)
	if ex.Kind != kindInstanceExport || ex.Index != 3 {
		t.Fatalf("export job %+v", ex)
	}
	p.waitJob(ex.ID, func(j jobView) bool { return j.State == stateRunning && j.Progress != nil && j.Progress.Done == 300 })
	if got := <-calls; got != (archiveCall{3, path, ""}) {
		t.Fatalf("archive worker %+v", got)
	}
	p.f.mu.Lock()
	in := p.f.instances[3]
	in.Busy = "bridging" // export's existing clone lock set includes bridge/start/stop
	p.f.instances[3] = in
	p.f.mu.Unlock()
	p.s.hub.dropCached()
	got := state()
	if got.State != "blocked" || got.Progress != nil {
		t.Errorf("exporting phone state=%q progress=%+v want blocked and no boot/cancel", got.State, got.Progress)
	}
	for _, verb := range []string{"start", "stop", "cancel"} {
		res := p.ask("POST", "/r/instances/3/"+verb, "")
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		var msg struct{ Error struct{ Code string } }
		if err == nil {
			err = json.Unmarshal(data, &msg)
		}
		if err != nil || res.StatusCode != http.StatusConflict || msg.Error.Code != "blocked" {
			t.Errorf("phone %s while exporting status=%d code=%q want 409 blocked; %v", verb, res.StatusCode, msg.Error.Code, err)
		}
	}
	jobs := p.s.listJobs()
	if len(jobs) != 1 || jobs[0].ID != ex.ID || jobs[0].State != stateRunning {
		t.Fatalf("phone actions changed archive job: %+v", jobs)
	}
	p.f.mu.Lock()
	powered := len(p.f.starts) + len(p.f.stops)
	p.f.mu.Unlock()
	if powered != 0 {
		t.Fatalf("phone actions requested power %d times", powered)
	}
	// Desktop job cancel, not the phone boot-cancel button, is allowed.
	expect(t, p.do("POST", "/api/jobs/"+ex.ID+"/cancel", "{}"), http.StatusOK, nil)
	p.waitJob(ex.ID, stateIs(stateCanceled))
	p.f.put(3, emu.StatusOffline)
	p.s.hub.dropCached()
	if got := state(); got.State != "off" || got.Progress != nil {
		t.Fatalf("after archive cancel: %+v", got)
	}
	t.Logf("paired phone real HTTP: offline -> %s while archive job, no power activity, desktop cancels archive -> offline", got.State)
}

func TestTouch(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	screenOf(h, rotation90)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.s.shots.mu.Lock()
	e := h.s.shots.entry(3)
	e.rotation = &shotRotation{ctx: ctx, cancel: cancel, known: true, angle: rotation90}
	e.invalidateShotRotation()
	h.s.shots.mu.Unlock()
	resp := h.do("GET", "/api/instances/3/screenshot?format=rgba", nil)
	resp.Body.Close()
	layout := resp.Header.Get("X-Shot-Layout")
	touch := func(i int, layout, fingers string) *http.Response {
		return h.do("POST", fmt.Sprintf("/api/instances/%d/input", i), fmt.Sprintf(`{"type":"touch","layout":%q,"fingers":%s}`, layout, fingers))
	}
	expect(t, touch(3, layout, `[{"id":7,"x":0.25,"y":1}]`), 200, nil)
	expectError(t, touch(3, "another", `[{"id":7,"x":0.5,"y":1}]`), 409, errs.Busy) // and it is lifted
	expect(t, touch(3, "another", `[]`), 200, nil)
	expectError(t, touch(3, layout, `[{"id":7,"x":1.5,"y":1}]`), 400, errs.InvalidArgument)
	expectError(t, touch(4, layout, `[{"id":7,"x":0,"y":0}]`), 409, errs.Busy)
	if want := []string{"3 desk [{7 0 0.25}]", "3 desk []", "3 desk []"}; !slices.Equal(h.f.touched, want) {
		t.Fatalf("%q", h.f.touched)
	}
}

// ModAVD/ModAVD#1081: with adb gone nobody says how the guest has turned its display. The picture stays as it was last
// known to stand, and a finger goes to the pixel under it all the same.
func TestTouchWithoutTheRotation(t *testing.T) {
	h := newHarness(t, nil)
	for _, i := range []int{3, 4} {
		if _, err := avd.Create(h.s.root, i, avd.CreateOptions{MemoryMB: 3072, CPU: 4, DataPartitionGB: 64, FPS: 60, Orientation: avd.OrientationPortrait}); err != nil {
			t.Fatal(err)
		}
	}
	// what a create of the new engine would check for is not here
	marker := filepath.Join(h.s.root.Dir, "mas-avd.json")
	var config map[string]any
	if text, err := os.ReadFile(marker); err != nil || json.Unmarshal(text, &config) != nil {
		t.Fatalf("%v: %s", err, text)
	}
	config["instances"] = map[string]any{"3": map[string]any{"engine": "next"}}
	text, _ := json.Marshal(config)
	if err := os.WriteFile(marker, text, 0o644); err != nil {
		t.Fatal(err)
	}
	if in, err := avd.Get(h.s.root, 3); err != nil || in.Engine != engine.Next {
		t.Fatalf("%+v %v", in, err)
	}
	screenOf(h, rotation0)
	h.f.put(4, emu.StatusOnline)
	boot := func(at string) {
		h.f.mu.Lock()
		in := h.f.instances[3]
		in.StartedAt = at
		h.f.instances[3] = in
		h.f.mu.Unlock()
		h.s.hub.dropCached()
		expect(t, h.do("GET", "/api/instances", nil), 200, nil) // the list is kept
	}
	boot("2026-12-31T10:00:00+08:00")
	var up atomic.Bool // adb
	var set func(displayRotation)
	said := make(chan struct{}, 1)
	var hangUp context.CancelFunc
	h.s.readDisplayRotation = func(ctx context.Context, _ int, serial string, publish func(displayRotation)) {
		if serial != h.s.mgr.Serial(3) {
			return
		}
		if !up.Load() {
			time.Sleep(time.Millisecond) // it takes adb a moment to say no
			return
		}
		ctx, hangUp = context.WithCancel(ctx)
		set = publish
		publish(rotation90)
		said <- struct{}{}
		<-ctx.Done()
	}
	snap := func(i int) (layout, turned string) {
		t.Helper()
		resp := h.do("GET", fmt.Sprintf("/api/instances/%d/screenshot?format=rgba", i), nil)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("capture: %d", resp.StatusCode)
		}
		return resp.Header.Get("X-Shot-Layout"), resp.Header.Get("X-Shot-Rotation")
	}
	// until waits for the watcher that has just ended or begun to be seen
	until := func(what string, ok func(layout, turned string) bool) string {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			layout, turned := snap(3)
			if ok(layout, turned) {
				return layout
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: layout %q, turned by %s", what, layout, turned)
			}
		}
	}
	input := func(i int, format string, a ...any) *http.Response {
		return h.do("POST", fmt.Sprintf("/api/instances/%d/input", i), fmt.Sprintf(format, a...))
	}
	const finger = `{"type":"touch","layout":%q,"fingers":[{"id":7,"x":0.25,"y":1}]}`
	retry := func() {
		h.s.shots.mu.Lock()
		h.s.shots.entry(3).rotationRetry = time.Time{}
		h.s.shots.mu.Unlock()
	}
	// connect: adb works again. A watcher that adb has just refused may still have to end.
	connect := func() {
		t.Helper()
		up.Store(true)
		for range 1000 {
			retry()
			snap(3)
			select {
			case <-said:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		t.Fatal("no watcher has started")
	}

	// never known: as the instance is set
	set270 := until("before the first rotation", func(layout, turned string) bool { return layout != "" && turned == "270" })
	if again, _ := snap(3); again != set270 {
		t.Fatalf("the layout does not last: %q, then %q", set270, again)
	}
	expect(t, input(3, finger, set270), 200, nil)
	// `input tap` wants the display as Android turns it
	expectError(t, input(3, `{"type":"tap","x":1,"y":1,"layout":%q}`, set270), 409, errs.Busy)
	expectError(t, input(3, `{"type":"swipe","x":1,"y":1,"to_x":2,"to_y":2,"ms":100,"layout":%q}`, set270), 409, errs.Busy)
	if layout, _ := snap(4); layout != "" {
		t.Fatalf("the classic engine takes no fingers, but there is a layout: %q", layout)
	}

	// known, and then adb goes: the picture stays, under another layout
	connect()
	known := until("the watcher", func(layout, turned string) bool { return turned == "90" && !strings.HasPrefix(layout, "h") })
	expectError(t, input(3, finger, set270), 409, errs.Busy)
	expect(t, input(3, `{"type":"tap","x":1,"y":1,"layout":%q}`, known), 200, nil)
	up.Store(false)
	hangUp()
	held := until("adb is gone", func(layout, turned string) bool { return strings.HasPrefix(layout, "h") })
	if _, turned := snap(3); turned != "90" {
		t.Fatalf("the picture turned to %s when adb went", turned)
	}
	expect(t, input(3, finger, held), 200, nil)
	// a watcher is tried again and again meanwhile, and a finger that is down does not notice
	frame := h.s.frame
	h.s.frame = func(root, serial string, format uint32, skip func(sharedFrame) bool) (sharedFrame, error) {
		for trying := true; trying; { // and it does so while the picture is read
			h.s.shots.mu.Lock()
			trying = h.s.shots.entry(3).rotation != nil
			h.s.shots.mu.Unlock()
			time.Sleep(100 * time.Microsecond)
		}
		return frame(root, serial, format, skip)
	}
	for range 50 {
		retry()
		if layout, turned := snap(3); layout != held || turned != "90" {
			t.Fatalf("a new watcher changed the layout: %q turned by %s, was %q", layout, turned, held)
		}
	}
	h.s.frame = frame
	expectError(t, input(3, `{"type":"tap","x":1,"y":1,"layout":%q}`, held), 409, errs.Busy)

	// it comes back while an app is starting turned: nothing is put on the picture until that is over
	connect()
	set(rotationPending)
	if layout, _ := snap(3); layout != "" {
		t.Fatalf("a layout in the middle of a turn: %q", layout)
	}
	set(rotation180)
	until("after the turn", func(layout, turned string) bool { return turned == "180" && layout != "" })
	up.Store(false)
	hangUp()
	until("adb is gone again", func(layout, turned string) bool { return turned == "180" && strings.HasPrefix(layout, "h") })

	// the next boot begins with the instance's own rotation
	boot("2026-12-31T11:00:00+08:00")
	until("another boot", func(layout, turned string) bool { return turned == "270" && strings.HasPrefix(layout, "h") })

	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if want := []string{"3 desk [{7 1 0.75}]", "3 desk []", "3 desk [{7 0 0.25}]"}; !slices.Equal(h.f.touched, want) {
		t.Fatalf("%q", h.f.touched)
	}
	if want := []string{"input tap 1 1"}; !slices.Equal(h.f.shells, want) {
		t.Fatalf("%q", h.f.shells)
	}
}
