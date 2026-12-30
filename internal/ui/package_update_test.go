package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/update"
)

const testPackageID = "v0.62.0@abc"

// packageFake is a Linux package with a newer one on GitHub.
type packageFake struct {
	mu       sync.Mutex
	version  string // installed, "" when the root is no package
	checkErr error
	gone     bool             // GitHub has another one by now
	gate     chan struct{}    // Prepare waits here when set
	blockers map[int][]string // by the number of calls of Blockers
	asked    [][]int          // what Blockers was told about instances that will stop
	finished []bool
}

func (p *packageFake) Status() *update.Status {
	st := &update.Status{Source: "github", Channel: "stable", CurrentVersion: p.version, Updatable: p.version != "", LinuxPackage: true, Notices: []string{}}
	if !st.Updatable {
		st.NotUpdatableReason, st.Advice = "不是整包", "手动替换"
	}
	return st
}

func (p *packageFake) Check(context.Context) (*update.Status, error) {
	st := p.Status()
	st.Checked, st.UpdateAvailable, st.LatestVersion, st.PackageID = true, true, "v0.62.0", testPackageID
	return st, p.checkErr
}

func (p *packageFake) Prepare(ctx context.Context, id string, report func(update.Progress)) (string, func(bool), error) {
	if id != testPackageID || p.gone {
		return "", nil, errs.New(errs.NotReady, "another package")
	}
	report(update.Progress{Stage: "downloading", Total: 2, Done: 1})
	if p.gate != nil {
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-p.gate:
		}
	}
	return "v0.62.0", func(install bool) {
		p.mu.Lock()
		p.finished = append(p.finished, install)
		p.mu.Unlock()
	}, nil
}

func (p *packageFake) Blockers(stopping []int) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, slices.Clone(stopping))
	return p.blockers[len(p.asked)], nil
}

type packageBackend struct {
	backend
	mu       sync.Mutex
	running  []int
	stopped  []int
	creating bool
	stuck    bool // an instance starts again while the others stop
}

func (b *packageBackend) RootInfo() emu.RootInfo { return emu.RootInfo{} }

func (b *packageBackend) List(context.Context) (*emu.ListResult, error) {
	list := &emu.ListResult{}
	if b.creating {
		list.Instances = append(list.Instances, emu.InstanceInfo{Index: 7, Status: emu.StatusCreating})
	}
	return list, nil
}

func (b *packageBackend) StopTargets(context.Context) ([]int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.running), nil
}

func (b *packageBackend) Stop(_ context.Context, i int, opt emu.StopOptions) (*emu.StopResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if opt.Force || !slices.Contains(b.running, i) {
		return nil, errors.New("unexpected stop")
	}
	b.stopped = append(b.stopped, i)
	b.running = slices.DeleteFunc(b.running, func(x int) bool { return x == i })
	if b.stuck {
		b.running = append(b.running, 9)
	}
	return &emu.StopResult{}, nil
}

type packageHarness struct {
	t    *testing.T
	s    *server
	pkg  *packageFake
	back *packageBackend
}

func newPackageHarness(t *testing.T, mod func(*Options)) *packageHarness {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	manifest := `{"version":"0.61.0","platform":"linux-x64","files":{"modavd":{"size":1,"sha256":"` + digest + `"},"modavd-gui":{"size":1,"sha256":"` + digest + `"}}}`
	if err := os.WriteFile(r.ManifestPath(), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &packageHarness{t: t, pkg: &packageFake{version: "v0.61.0"}, back: &packageBackend{}}
	opt := Options{Root: r, Package: h.pkg, Reopen: &Reopen{Exe: "modavd-gui"}, newBackend: func(*logx.Logger) backend { return h.back }}
	if mod != nil {
		mod(&opt)
	}
	if h.s, err = newServer(opt); err != nil {
		t.Fatal(err)
	}
	h.s.port = 18181
	t.Cleanup(func() { h.s.cancel(); h.s.jobCancel(); h.s.hub.closeAll(); h.s.jobs.waitIdle(5 * time.Second) })
	return h
}

func (h *packageHarness) do(method, path, body string, code int, out any) {
	h.t.Helper()
	const base = "http://127.0.0.1:18181"
	req := httptest.NewRequest(method, base+path, strings.NewReader(body))
	req.Header.Set("Cookie", h.s.cookieName()+"="+h.s.token)
	req.Header.Set("Origin", base)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, req)
	if w.Code != code {
		h.t.Fatalf("%s %s: %d %s, want %d", path, body, w.Code, w.Body, code)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *packageHarness) view() (v updateView) {
	h.t.Helper()
	h.do("GET", "/api/update", "", 200, &v)
	return v
}

// apply asks for the update of what the check offers and waits for the job.
func (h *packageHarness) apply(body string, meanwhile func(id string)) jobView {
	h.t.Helper()
	var v updateView
	h.do("POST", "/api/update/check", "{}", 200, &v)
	if !v.UpdateAvailable || v.PackageID != testPackageID {
		h.t.Fatalf("checked: %+v", v)
	}
	var j jobView
	h.do("POST", "/api/update/apply", body, http.StatusAccepted, &j)
	if meanwhile != nil {
		meanwhile(j.ID)
	}
	job, err := h.s.jobByID(j.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	select {
	case <-job.done:
	case <-time.After(10 * time.Second):
		h.t.Fatal("the job does not end")
	}
	return h.s.jobView(job)
}

const applyRequest = `{"package_id":"` + testPackageID + `","confirmed":[3]}`

func TestLinuxPackageUpdate(t *testing.T) {
	h := newPackageHarness(t, nil)
	h.back.running = []int{3}
	if v := h.view(); !v.LinuxPackage || !v.CanInstall || v.InstallByCLI || v.UpdateAvailable || v.PackageID != "" {
		t.Fatalf("before the check: %+v", v)
	}
	end := h.apply(applyRequest, nil)
	if end.State != stateDone || !h.s.handingOff.Load() || !slices.Equal(h.back.stopped, []int{3}) || !slices.Equal(h.pkg.finished, []bool{true}) {
		t.Fatalf("%+v, stopped %v, finished %v", end, h.back.stopped, h.pkg.finished)
	}
	// before any instance was stopped, knowing which ones would be, and again after
	if len(h.pkg.asked) != 2 || !slices.Equal(h.pkg.asked[0], []int{3}) || len(h.pkg.asked[1]) != 0 {
		t.Errorf("blockers %v", h.pkg.asked)
	}
	select {
	case <-h.s.exitReq:
	case <-time.After(10 * time.Second):
		t.Error("the manager does not exit")
	}
}

func TestLinuxPackageUpdateRefusals(t *testing.T) {
	for _, tc := range []struct {
		name      string
		set       func(h *packageHarness)
		code, say string
		stopped   []int
		checked   bool // the version is still offered
	}{
		{"program in the way", func(h *packageHarness) {
			h.pkg.blockers = map[int][]string{1: {"modavd mcp（pid 11）", "Fishtank（pid 12）"}}
		}, errs.Busy, "modavd mcp（pid 11）、Fishtank（pid 12）", nil, true},
		{"program started meanwhile", func(h *packageHarness) { h.pkg.blockers = map[int][]string{2: {"modavd（pid 13）"}} }, errs.Busy, "pid 13", []int{3}, true},
		{"instance started meanwhile", func(h *packageHarness) { h.back.running = []int{3, 4} }, errs.Busy, "4", nil, true},
		{"instance being created", func(h *packageHarness) { h.back.creating = true }, errs.Busy, "7", nil, true},
		{"instance that does not stay off", func(h *packageHarness) { h.back.stuck = true }, errs.Busy, "", []int{3}, true},
		{"another package by now", func(h *packageHarness) { h.pkg.gone = true }, errs.NotReady, "another package", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newPackageHarness(t, nil)
			h.back.running = []int{3}
			tc.set(h)
			end := h.apply(applyRequest, nil)
			if end.State != stateFailed || end.Error.Code != tc.code || !strings.Contains(end.Error.Message, tc.say) {
				t.Fatalf("%+v %+v", end, end.Error)
			}
			if !slices.Equal(h.back.stopped, tc.stopped) || h.s.handingOff.Load() || slices.Contains(h.pkg.finished, true) {
				t.Errorf("stopped %v, finished %v", h.back.stopped, h.pkg.finished)
			}
			if !h.pkg.gone && len(h.pkg.finished) != 1 {
				t.Errorf("the prepared package was not given up: %v", h.pkg.finished)
			}
			v := h.view()
			if v.UpdateAvailable != tc.checked || v.LastUpdateFailure == nil || v.LastUpdateFailure.Code != tc.code {
				t.Errorf("%+v %+v", v, v.LastUpdateFailure)
			}
			if err := h.s.checkFree(kindStart, 3); err != nil {
				t.Errorf("instances stay locked: %v", err)
			}
		})
	}

	h := newPackageHarness(t, nil)
	h.pkg.gate = make(chan struct{})
	end := h.apply(applyRequest, func(id string) {
		if _, err := h.s.cancelJob(id); err != nil {
			t.Error(err)
		}
	})
	if end.State != stateCanceled || h.s.handingOff.Load() || len(h.back.stopped) != 0 {
		t.Errorf("canceled: %+v", end)
	}
}

// Nothing starts without the exact package and the list of instances that the user agreed to.
func TestLinuxPackageUpdateNeedsConsent(t *testing.T) {
	h := newPackageHarness(t, nil)
	h.do("POST", "/api/update/apply", applyRequest, http.StatusUnprocessableEntity, nil) // nothing was checked
	h.do("POST", "/api/update/check", "{}", 200, nil)
	for _, body := range []string{`{}`, `{"confirmed":[]}`, `{"package_id":"v0.62.0@other","confirmed":[]}`, `{"package_id":"` + testPackageID + `"}`} {
		h.do("POST", "/api/update/apply", body, http.StatusUnprocessableEntity, nil)
	}
	h.pkg.checkErr = errs.New(errs.UpdateUnavailable, "offline")
	h.do("POST", "/api/update/check", "{}", 200, nil)
	if v := h.view(); v.Error == nil || len(h.s.listJobs()) != 0 {
		t.Errorf("%+v", v)
	}
}

// can_install is false where the update is up to the user, with the reason.
func TestLinuxPackageUpdateByHand(t *testing.T) {
	for what, mod := range map[string]func(*Options){
		"no package":      func(o *Options) { o.Package.(*packageFake).version = "" },
		"unknown program": func(o *Options) { o.Reopen = nil },
	} {
		h := newPackageHarness(t, mod)
		v := h.view()
		if v.CanInstall || v.Updatable || v.NotUpdatableReason == "" || v.Advice == "" || !v.LinuxPackage {
			t.Errorf("%s: %+v", what, v)
		}
		h.do("POST", "/api/update/apply", applyRequest, http.StatusUnprocessableEntity, nil)
	}
	h := newPackageHarness(t, nil)
	h.s.pkg = nil // a manager from another folder that was given this root
	if st := h.pkg.Status(); h.s.packageInstallable(st) || st.Updatable || st.NotUpdatableReason == "" {
		t.Errorf("another manager: %+v", st)
	}
}
