package phone

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/remotemodule"
)

const (
	meshURL   = "http://100.101.102.103:20080"
	publicURL = "https://pc.example.net"
)

// fakeModules stands in for the process: the other ends of its pipes.
type fakeModules struct {
	mu     sync.Mutex
	fail   error
	starts []string // public or not
	now    *fakeModule
}

type fakeModule struct {
	client *http.Client
	status *io.PipeWriter
	done   chan struct{}
	end    func()
	conn   net.Conn
}

func (m *fakeModules) start(dir, sum string, public bool) (*remotemodule.Process, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	if err := remotemodule.Verify(dir, sum); err != nil {
		return nil, err
	}
	m.starts = append(m.starts, fmt.Sprint(public))
	here, there := net.Pipe()
	out, in := io.Pipe()
	f := &fakeModule{status: in, done: make(chan struct{}), conn: there}
	f.end = sync.OnceFunc(func() { here.Close(); there.Close(); in.Close(); close(f.done) })
	var h2 http.Protocols
	h2.SetUnencryptedHTTP2(true)
	first := true
	f.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Protocols: &h2, DisableCompression: true,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			if !first {
				return nil, errors.New("the pipe is there once")
			}
			first = false
			return there, nil
		}}}
	m.now = f
	return remotemodule.NewProcess(&endingConn{here, f.end}, out, f.done, f.end), nil
}

// endingConn ends the module when it is closed, as the pipes of a real one do.
type endingConn struct {
	net.Conn
	end func()
}

func (c *endingConn) Close() error { go c.end(); return nil }

func (m *fakeModules) running() *fakeModule {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now != nil {
		select {
		case <-m.now.done:
		default:
			return m.now
		}
	}
	return nil
}

func (m *fakeModules) started() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.starts)
}

func (f *fakeModule) say(v any) {
	data, _ := json.Marshal(v)
	f.status.Write(append(data, '\n'))
}

func moduleFile(t *testing.T, version string) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("MZ" + strings.Repeat("\x00", 0x3a))
	binary.Write(&b, binary.LittleEndian, uint32(0x40))
	b.WriteString("PE\x00\x00")
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64})
	b.WriteString(strings.Repeat("\x00", 200) + "MODAVD-REMOTE-MODULE interface=1 version=" + version + ";")
	p := filepath.Join(t.TempDir(), "built.exe")
	if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

var ways = []remotemodule.Way{{Kind: "mesh", URL: meshURL}, {Kind: "public", URL: publicURL}}

func ptr[T any](v T) *T { return &v }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// remote is a manager with a module that runs and can be reached in both ways.
func (f *fixture) remote() *fixture {
	f.t.Helper()
	f.on()
	must(f.t, f.s.ImportModule(moduleFile(f.t, "0.1.0")))
	must(f.t, f.s.SetRemote(ptr(true), ptr(true)))
	f.ready()
	return f
}

func (f *fixture) ready() {
	f.t.Helper()
	eventually(f.t, "the module runs", func() bool { return f.mod.running() != nil && f.s.View().Remote.State == "starting" })
	f.mod.running().say(remotemodule.Status{State: "ready", Ways: ways, Public: true})
	eventually(f.t, "the module is ready", func() bool { return f.s.View().Remote.State == "ready" })
}

// far is a phone that comes through the module.
func (f *fixture) far(way string) *handset {
	return &handset{f: f, host: strings.SplitN(map[string]string{"mesh": meshURL, "public": publicURL}[way], "//", 2)[1], client: f.mod.running().client, way: way}
}

// letIn pairs h the way a user does.
func (f *fixture) letIn(h *handset) string {
	f.t.Helper()
	ticket := h.scan()
	v := f.s.View()
	must(f.t, f.s.Confirm(v.Confirm.ID, true))
	h.pairWith(`{"ticket":"` + ticket + `"}`)
	devices := f.s.View().Devices
	return devices[len(devices)-1].ID
}

func (h *handset) scan() string {
	h.f.t.Helper()
	got := h.want(202, "", "POST", "/r/pair", `{"secret":"`+h.f.openPage().Secret+`"}`)
	var body confirmBody
	json.Unmarshal([]byte(got.body), &body)
	v := h.f.s.View()
	if body.Confirm.Ticket == "" || body.Confirm.Wait != 120 || v.Confirm == nil || v.Confirm.Number != body.Confirm.Number || len(v.Confirm.Number) != 2 || v.Confirm.Via != h.way || v.Confirm.Name != "23127PN0CC" {
		h.f.t.Fatalf("%s, computer: %+v", got.body, v.Confirm)
	}
	return body.Confirm.Ticket
}

// Without a module everything is as if there were none: what the page is told, what is on the disk, who may connect.
func TestNoModule(t *testing.T) {
	f := newFixture(t).on()
	h, _ := f.paired(phoneAddr)
	data, _ := json.Marshal(f.s.View())
	for _, word := range []string{"remote", "confirm", "via"} {
		if strings.Contains(string(data), word) || strings.Contains(f.file(), word) {
			t.Errorf("%q in %s or %s", word, data, f.file())
		}
	}
	if got := h.do("GET", "/r/state", ""); strings.Contains(got.body, "via") {
		t.Error(got.body)
	}
	for _, err := range []error{f.s.SetRemote(ptr(true), nil), f.s.RemoveModule(), f.s.Confirm("0123456789abcdef", true)} {
		if err == nil {
			t.Error("accepted")
		}
	}
	if len(f.mod.started()) != 0 {
		t.Error("something was started")
	}
	if got := f.net.hosts(); !slices.Equal(got, []string{lanHost}) {
		t.Errorf("listens on %v", got)
	}
	// the headers of a module say nothing in the LAN, and neither does a ticket
	stranger := f.phone("192.168.1.60")
	stranger.want(401, "unpaired", "GET", "/r/state", "", header(remotemodule.WayHeader, "mesh"), header(remotemodule.PeerHeader, "100.1.1.1:1"))
	stranger.want(400, "bad_request", "POST", "/r/pair", `{"ticket":"x"}`)
	if _, err := os.Stat(f.s.moduleDir()); !errors.Is(err, os.ErrNotExist) {
		t.Error("there is a folder for a module")
	}
}

func TestRemoteIsOffUntilSwitchedOn(t *testing.T) {
	f := newFixture(t).on()
	must(t, f.s.ImportModule(moduleFile(t, "0.1.0")))
	v := f.s.View().Remote
	if v == nil || v.Version != "0.1.0" || v.Enabled || v.Public || v.State != "off" {
		t.Fatalf("%+v", v)
	}
	if err := f.s.ImportModule(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("imported nothing")
	}
	must(t, f.s.SetRemote(ptr(true), nil))
	eventually(t, "it runs", func() bool { return f.mod.running() != nil })
	first := f.mod.running()
	// the module offers the internet, but nobody has allowed it
	first.say(remotemodule.Status{State: "ready", Ways: ways, Public: true})
	eventually(t, "it is ready", func() bool { return f.s.View().Remote.State == "ready" })
	if got := f.s.View().Addresses; len(got) != 2 || got[1] != (AddressView{Name: "mesh", URL: meshURL, Via: "mesh"}) {
		t.Fatalf("%+v", got)
	}
	f.far("public").want(403, "closed", "GET", "/", "")
	f.far("mesh").want(200, "", "GET", "/", "")
	// allowed: the module is started again and told
	must(t, f.s.SetRemote(nil, ptr(true)))
	f.ready()
	if got := f.mod.started(); !slices.Equal(got, []string{"false", "true"}) || f.mod.running() == first {
		t.Fatal(got)
	}
	f.far("public").want(200, "", "GET", "/", "")
	// phone access as a whole ends it, and so does the manager
	must(t, f.s.Set(ptr(false), nil))
	eventually(t, "it has ended", func() bool { return f.mod.running() == nil })
	if v := f.s.View(); len(v.Addresses) != 0 || v.Remote.State != "off" || !v.Remote.Enabled {
		t.Fatalf("%+v", v)
	}
	must(t, f.s.Set(ptr(true), nil))
	f.ready()
	f.s.Close()
	if f.mod.running() != nil {
		t.Fatal("it runs without the manager")
	}
}

func TestRemotePairing(t *testing.T) {
	f := newFixture(t).remote()
	h := f.far("public")
	h.want(401, "unpaired", "GET", "/r/state", "")
	h.want(403, "scan", "POST", "/r/hello", "")
	code := f.openPage().Code
	for range codeTry + 1 {
		h.want(403, "scan", "POST", "/r/pair", `{"code":"000000"}`)
	}
	h.want(403, "scan", "POST", "/r/pair", `{"code":"`+code+`"}`) // even the right one
	h.want(403, "pair_over", "POST", "/r/pair", `{"secret":"wrong"}`)
	h.want(400, "bad_request", "POST", "/r/pair", `{"secret":"a","ticket":"b"}`)
	if p := f.openPage(); p.Code != code {
		t.Error("guessing from outside has cost the user the code")
	}

	ticket := h.scan()
	h.want(202, "", "POST", "/r/pair", `{"ticket":"`+ticket+`"}`)
	h.want(401, "unpaired", "GET", "/r/state", "")
	h.want(403, "pair_over", "POST", "/r/pair", `{"ticket":"other"}`)
	f.far("mesh").want(403, "pair_over", "POST", "/r/pair", `{"ticket":"`+ticket+`"}`)
	// a second phone has to wait, and the code it has scanned stays good
	second := f.openPage().Secret
	f.far("mesh").want(429, "slow_down", "POST", "/r/pair", `{"secret":"`+second+`"}`)
	must(t, f.s.Confirm(f.s.View().Confirm.ID, false))
	if f.s.View().Confirm != nil {
		t.Error("still asked")
	}
	h.want(403, "refused", "POST", "/r/pair", `{"ticket":"`+ticket+`"}`)
	h.want(403, "pair_over", "POST", "/r/pair", `{"ticket":"`+ticket+`"}`)
	if f.openPage().Secret != second {
		t.Error("the code of the second phone is gone")
	}

	ticket = h.scan()
	id := f.s.View().Confirm.ID
	f.clock.add(confirmLife)
	if err := f.s.Confirm(id, true); err == nil {
		t.Error("allowed too late")
	}
	h.want(403, "pair_over", "POST", "/r/pair", `{"ticket":"`+ticket+`"}`)

	dev := f.letIn(h)
	v := f.s.View()
	if d := v.Devices[0]; len(v.Devices) != 1 || d.ID != dev || d.Control || d.Via != "public" || v.Confirm != nil {
		t.Fatalf("%+v", v)
	}
	if got := h.do("GET", "/r/state", ""); !strings.Contains(got.body, `"control":false,"via":"public"`) || len(got.header.Values("Set-Cookie")) != 1 || !strings.Contains(got.header.Get("Set-Cookie"), "; Secure") {
		t.Fatalf("%s %v", got.body, got.header)
	}
	if log := f.logged(); strings.Contains(log, ticket) || strings.Contains(log, strings.SplitN(h.cookie, "=", 2)[1]) {
		t.Error("a key in the log")
	}
}

func TestRemoteOnlyViews(t *testing.T) {
	f := newFixture(t).remote()
	h := f.far("mesh")
	id := f.letIn(h)
	if err := f.s.SetControl(id, true); err == nil {
		t.Error("it may be given control")
	}
	must(t, f.s.SetControl(id, false))
	for _, path := range []string{"start", "stop", "cancel", "input"} {
		h.want(403, "view_only", "POST", "/r/instances/0/"+path, `{"type":"key","key":"home"}`)
	}
	h.want(403, "view_only", "GET", "/r/instances/0/screen?take=1", "")
	if got := f.back.called(); len(got) != 0 {
		t.Fatal(got)
	}
	h.want(200, "", "GET", "/r/instances/0/thumb", "")
	// a file somebody has written that says otherwise is not believed
	must(t, f.s.save())
	f.s.Close()
	text := f.file()
	if err := os.WriteFile(f.path, []byte(strings.Replace(text, `"control":false,"via"`, `"control":true,"via"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	f.open()
	if v := f.s.View(); v.Enabled || len(v.Devices) != 0 {
		t.Fatalf("%+v", v)
	}
}

// A key is good for the way it was given for; and the module's way is checked like the LAN's.
func TestRemoteWaysApart(t *testing.T) {
	f := newFixture(t).remote()
	mesh, public := f.far("mesh"), f.far("public")
	f.letIn(mesh)
	f.letIn(public)
	lan, _ := f.paired(phoneAddr)
	for _, h := range []*handset{mesh, public, lan} {
		h.want(200, "", "GET", "/r/state", "")
		for _, other := range []*handset{mesh, public, lan} {
			if other != h {
				h.want(401, "unpaired", "GET", "/r/state", "", header("Cookie", other.cookie))
			}
		}
	}
	for name, change := range map[string]change{
		"another way's host": func(r *http.Request) { r.Host = public.host },
		"the LAN's host":     func(r *http.Request) { r.Host = lanHost },
		"another origin":     header("Origin", publicURL),
		"a proxy before it":  header("X-Forwarded-For", "1.2.3.4"),
	} {
		if got := mesh.do("GET", "/r/state", "", change); got.status != 403 || got.Error.Code != "forbidden" {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
	mesh.want(403, "forbidden", "POST", "/r/hello", "", header("Origin", ""))
	mesh.want(403, "forbidden", "GET", "/r/instances/0/screen", "", header("X-ModAVD", ""))
	for _, way := range []change{header(remotemodule.WayHeader, ""), header(remotemodule.WayHeader, "lan"), func(r *http.Request) { r.Header.Add(remotemodule.WayHeader, "public") }} {
		mesh.want(403, "closed", "GET", "/r/state", "", way)
	}
	mesh.want(404, "not_found", "GET", "/api/phone", "")
}

// The answers share one connection: none may end it for the others, and a phone that goes takes nothing along.
func TestRemoteStreams(t *testing.T) {
	f := newFixture(t).remote()
	h, other := f.far("mesh"), f.far("public")
	id := f.letIn(h)
	f.letIn(other)
	ev := h.events()
	ev.want("state", "")
	p := h.screen("0/screen")
	p.want(kindSize, `{"h":720,"w":1280}`)
	p.want(kindFrame, "picture 1")
	evOther := other.events()
	evOther.want("state", "")
	if v := f.s.View(); v.Devices[0].Using == nil {
		t.Error("nobody is said to look")
	}
	must(t, f.s.Disconnect(id))
	p.over("taken")
	must(t, f.s.Remove(id))
	ev.want("bye", `{"why":"removed"}`)
	h.want(401, "unpaired", "GET", "/r/state", "")
	other.want(200, "", "GET", "/r/state", "")
	must(t, f.s.SetRemote(ptr(false), nil))
	evOther.want("bye", `{"why":"off"}`)
	eventually(t, "it has ended", func() bool { return f.mod.running() == nil })
	if got := f.net.hosts(); !slices.Equal(got, []string{lanHost}) {
		t.Errorf("the LAN: %v", got)
	}
}

func TestRemoteLimits(t *testing.T) {
	f := newFixture(t).remote()
	h := f.far("mesh")
	f.letIn(h)
	// strangers who send nothing after they began
	var bodies []*io.PipeWriter
	for range maxRemoteStrangers {
		r, w := io.Pipe()
		bodies = append(bodies, w)
		go f.far("public").send("POST", "/r/pair", "", func(q *http.Request) {
			q.Body = r
			q.ContentLength = 100
			q.Header.Set("Content-Type", "application/json")
		})
	}
	inside := func(n int) func() bool {
		return func() bool { f.s.mu.Lock(); defer f.s.mu.Unlock(); return f.s.remote.strangers["public"] == n }
	}
	eventually(t, "they are all in", inside(maxRemoteStrangers))
	f.far("public").want(429, "slow_down", "GET", "/", "")
	h.want(200, "", "GET", "/r/state", "")
	f.far("mesh").want(200, "", "GET", "/", "") // a new phone in the private network does not notice
	for _, w := range bodies {
		w.CloseWithError(errors.New("gone"))
	}
	eventually(t, "they are gone", inside(0))
	f.far("public").want(200, "", "GET", "/", "")
}

// A picture that does not move, and instances that do nothing: the streams stay. With HTTP/2 a write deadline that is left
// behind ends them.
func TestRemoteStillStreams(t *testing.T) {
	t.Parallel()
	f := newFixture(t).remote()
	h := f.far("mesh")
	f.letIn(h)
	h.client = &http.Client{Transport: h.client.Transport} // without the time limit of the others
	ev, p := h.events(), h.screen("0/screen")
	ev.want("state", "")
	p.want(kindSize, `{"h":720,"w":1280}`)
	p.want(kindFrame, "picture 1")
	began := time.Now()
	p.want(kindAlive, "")
	ev.want("ping", "")
	if took := time.Since(began); took < writeTime+time.Second {
		t.Fatalf("over after %v: too early to say anything", took)
	}
	f.back.set(func() { f.back.frame.ID, f.back.frame.JPEG = "2", []byte("picture 2") })
	p.want(kindFrame, "picture 2")
}

// The places of the module's phones are not the LAN's.
func TestRemoteViewers(t *testing.T) {
	f := newFixture(t).remote()
	a, b := f.far("mesh"), f.far("public")
	f.letIn(a)
	f.letIn(b)
	pic := a.screen("0/screen")
	pic.want(kindSize, `{"h":720,"w":1280}`)
	b.want(429, "too_many", "GET", "/r/instances/3/screen", "")
	for k, at := range []string{"1", "2"} {
		lan, _ := f.paired(fmt.Sprintf("192.168.1.%d", 60+k))
		lan.screen(at + "/screen")
	}
	third, _ := f.paired("192.168.1.70")
	third.want(429, "too_many", "GET", "/r/instances/4/screen", "")
}

// What nobody reads would take the whole connection's share.
func TestRemoteBody(t *testing.T) {
	f := newFixture(t).remote()
	h := f.far("mesh")
	f.letIn(h)
	h.want(400, "bad_request", "GET", "/r/events", strings.Repeat("x", 1<<20))
	h.want(200, "", "GET", "/r/state", "")
}

// Settings that cannot be read say nothing of a module: its file goes, for nothing could remove it later.
func TestModuleLeftOver(t *testing.T) {
	f := newFixture(t).remote()
	f.s.Close()
	must(t, os.WriteFile(f.path, []byte("{"), 0o600))
	f.open()
	eventually(t, "the file is gone", func() bool { _, err := os.Stat(f.s.moduleDir()); return errors.Is(err, os.ErrNotExist) })
	if f.s.View().Remote != nil {
		t.Error("there is a module")
	}

	// a folder in the place of the file: it is there, and cannot be read now
	f = newFixture(t).remote()
	f.s.Close()
	must(t, errors.Join(os.Remove(f.path), os.Mkdir(f.path, 0o700)))
	f.open()
	f.s.Close() // after it has looked
	if _, err := os.Stat(remotemodule.Path(f.s.moduleDir())); err != nil {
		t.Errorf("the module was deleted: %v", err)
	}
}

func TestRemoteRunsOut(t *testing.T) {
	f := newFixture(t).remote()
	h, far := f.far("mesh"), f.far("public")
	f.letIn(h)
	f.letIn(far)
	day := 24 * time.Hour
	for range 6 {
		f.clock.add(day)
		far.want(200, "", "GET", "/r/state", "")
		f.s.check()
	}
	if v := f.s.View().Remote; !v.Public {
		t.Fatalf("%+v", v)
	}
	for range 7 {
		f.clock.add(day)
		h.want(200, "", "GET", "/r/state", "") // the private network does not count
		f.s.check()
	}
	if v := f.s.View().Remote; v.Public || !v.PublicIdle || !v.Enabled {
		t.Fatalf("%+v", v)
	}
	f.ready()
	if got := f.mod.started(); got[len(got)-1] != "false" {
		t.Fatal(got)
	}
	// used every day, the key still ends 30 days after the pairing
	h = &handset{f: f, host: h.host, way: h.way, cookie: h.cookie, client: f.mod.running().client}
	for range 16 {
		f.clock.add(day)
		h.want(200, "", "GET", "/r/state", "")
	}
	f.clock.add(day)
	h.want(401, "unpaired", "GET", "/r/state", "")
	f.s.check()
	if v := f.s.View(); len(v.Devices) != 0 {
		t.Fatalf("%+v", v.Devices)
	}
}

func TestModuleTrouble(t *testing.T) {
	f := newFixture(t).on()
	f.mod.fail = errors.New("no")
	must(t, f.s.ImportModule(moduleFile(t, "0.1.0")))
	must(t, f.s.SetRemote(ptr(true), nil))
	eventually(t, "it is said", func() bool { return f.s.View().Remote.State == "failed" })
	f.mod.mu.Lock()
	f.mod.fail = nil
	f.mod.mu.Unlock()
	must(t, f.s.SetRemote(ptr(false), nil))
	must(t, f.s.SetRemote(ptr(true), nil))
	eventually(t, "it runs", func() bool { return f.mod.running() != nil })
	m := f.mod.running()
	for _, c := range []struct {
		say           remotemodule.Status
		state, reason string
	}{
		{remotemodule.Status{State: "failed", Reason: "setup"}, "failed", "setup"},
		{remotemodule.Status{State: "failed", Reason: "<b>"}, "failed", ""},
		{remotemodule.Status{State: "starting"}, "starting", ""},
		{remotemodule.Status{State: "?"}, "failed", ""},
		{remotemodule.Status{State: "ready"}, "failed", ""}, // but nowhere
		{remotemodule.Status{State: "ready", Ways: ways[:1]}, "ready", ""},
	} {
		m.say(c.say)
		eventually(t, fmt.Sprintf("%+v", c), func() bool { v := f.s.View().Remote; return v.State == c.state && v.Reason == c.reason })
	}
	io.WriteString(m.status, "panic: 100.1.2.3 went wrong\n")
	eventually(t, "it is logged", func() bool { return strings.Contains(f.logged(), "went wrong") })
	if v := f.s.View().Remote; v.State != "ready" {
		t.Errorf("%+v", v)
	}
	// The module may be restarted before the next poll. Observe the actual failed view when it is published.
	failed := make(chan struct{})
	var once sync.Once
	f.mu.Lock()
	f.watchChanged = func() {
		select {
		case <-m.done:
		default:
			return
		}
		v := f.s.View()
		if v.Remote.State == "failed" && len(v.Addresses) == 1 && f.mod.running() == nil {
			once.Do(func() { close(failed) })
		}
	}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.watchChanged = nil; f.mu.Unlock() }()
	m.end() // it crashes
	eventually(t, "that is said", func() bool {
		select {
		case <-failed:
			return true
		default:
			return false
		}
	})
	f.s.wakeRemote() // the wait is over
	eventually(t, "it runs again", func() bool { n := f.mod.running(); return n != nil && n != m })
}

// A module that hangs is started again; one that is only quiet is not.
func TestModuleHangs(t *testing.T) {
	every, wait := modulePingEvery, modulePingWait
	modulePingEvery, modulePingWait = 100*time.Millisecond, time.Second
	t.Cleanup(func() { modulePingEvery, modulePingWait = every, wait })
	f := newFixture(t).remote()
	first := f.mod.running()
	f.far("mesh").want(200, "", "GET", "/", "")
	time.Sleep(1500 * time.Millisecond)
	if f.mod.running() != first {
		t.Fatal("a quiet module was ended")
	}
	must(t, f.s.SetRemote(ptr(false), nil))
	must(t, f.s.SetRemote(ptr(true), nil))
	eventually(t, "it runs again", func() bool { return f.mod.running() != nil && f.mod.running() != first })
	hung := f.mod.running()
	go io.Copy(io.Discard, hung.conn)
	hung.conn.Write([]byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x00\x04\x00\x00\x00\x00\x00")) // says hello, then nothing
	eventually(t, "the hung module was ended", func() bool {
		select {
		case <-hung.done:
			return true
		default:
			return false
		}
	})
	eventually(t, "that is shown", func() bool { return f.s.View().Remote.State == "failed" })
}

func TestModuleFileChanged(t *testing.T) {
	f := newFixture(t).remote()
	f.letIn(f.far("mesh"))
	path := remotemodule.Path(f.s.moduleDir())
	f.s.Close()
	must(t, os.WriteFile(path, []byte("something else"), 0o600))
	n := len(f.mod.started())
	f.open()
	eventually(t, "it is noticed", func() bool { return f.s.View().Remote.State == "changed" })
	if v := f.s.View(); v.Remote.Enabled || v.Remote.Public || !v.Enabled || len(f.mod.started()) != n {
		t.Fatalf("%+v", v.Remote)
	}
	if err := f.s.SetRemote(ptr(true), nil); err == nil {
		t.Fatal("switched on")
	}
	must(t, f.s.ImportModule(moduleFile(t, "0.2.0")))
	if v := f.s.View().Remote; v.State != "off" || v.Version != "0.2.0" {
		t.Fatalf("%+v", v)
	}
	must(t, f.s.SetRemote(ptr(true), nil))
	f.ready()
	// changed between two starts
	must(t, f.s.SetRemote(ptr(false), nil))
	eventually(t, "it has ended", func() bool { return f.mod.running() == nil })
	must(t, os.WriteFile(path, []byte("again"), 0o600))
	must(t, f.s.SetRemote(ptr(true), nil))
	eventually(t, "it is noticed", func() bool { return f.s.View().Remote.State == "changed" })
}

func TestRemoveModule(t *testing.T) {
	f := newFixture(t).remote()
	lan, id := f.paired(phoneAddr)
	h := f.far("mesh")
	gone := f.letIn(h)
	f.letIn(f.far("public"))
	must(t, f.s.Remove(gone))
	must(t, f.s.RemoveModule())
	v := f.s.View()
	if v.Remote != nil || len(v.Devices) != 1 || v.Devices[0].ID != id || f.mod.running() != nil || f.s.Restore(gone) == nil {
		t.Fatalf("%+v", v)
	}
	if _, err := os.Stat(f.s.moduleDir()); !errors.Is(err, os.ErrNotExist) {
		t.Error("the file is still there")
	}
	if strings.Contains(f.file(), "remote") || strings.Contains(f.file(), "via") {
		t.Error(f.file())
	}
	lan.want(200, "", "GET", "/r/state", "")
}

func TestWayPort(t *testing.T) {
	for _, c := range []struct {
		kind, url string
		ok        bool
	}{
		{"mesh", meshURL, true}, {"mesh", "https://pc.example.net", true}, {"public", publicURL, true}, {"public", "https://phone.example.com:8443", true},
		{"public", "http://phone.example.com", false}, // not without TLS
		{"lan", meshURL, false}, {"mesh", "", false}, {"mesh", meshURL + "/", false}, {"mesh", meshURL + "/#p=x", false},
		{"mesh", "http://a@100.1.1.1", false}, {"mesh", "http://127.0.0.1:20080", false}, {"mesh", "http://0.0.0.0", false}, {"mesh", "ftp://a.b", false},
		{"public", "https://localhost", false}, {"public", "https://EXAMPLE.com", false}, {"public", "https://a.b\nc.d", false}, {"public", "javascript:alert(1)", false},
	} {
		if p, ok := wayPort(remotemodule.Way{Kind: c.kind, URL: c.url}); ok != c.ok || ok && (p.origin != c.url || p.via != c.kind) {
			t.Errorf("%s %q: %v %+v", c.kind, c.url, ok, p)
		}
	}
}
