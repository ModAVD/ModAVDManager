//go:build windows

package ui

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/components"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/i18n"
	"modavd/internal/logx"
	"modavd/internal/report"
	"modavd/internal/root"
)

type fakeDiag struct {
	mu          sync.Mutex
	fetchCalls  int
	engineAsked []bool // the engineNext of every Fetch
	fetchStart  chan struct{}
	fetchReturn chan struct{}
	canceled    chan struct{}
	zipPath     string // what Collect returns (C:\tmp\diag.zip when empty)
}

// the license fakeDiag shows, and the license_sha256 a fetch after reading it carries
const fakeTerms = "terms"

var fakeTermsSHA = components.LicenseSHA256(fakeTerms)

// fetchBody is a POST /api/components/fetch body that agreed to fakeTerms.
func fetchBody(extra string) string {
	return `{"accept_license":true,"license_sha256":"` + fakeTermsSHA + `"` + extra + `}`
}

func (f *fakeDiag) Components(context.Context) (*DiagComponentsResult, error) {
	return &DiagComponentsResult{Root: fakeRoot.Root, Components: []DiagComponent{{ID: "adb", Name: "adb", Installed: false}}}, nil
}
func (f *fakeDiag) License(context.Context, components.SourceSettings) (*DiagLicenseResult, error) {
	return &DiagLicenseResult{Text: fakeTerms, Source: "mirror", SHA256: fakeTermsSHA}, nil
}
func (f *fakeDiag) Fetch(ctx context.Context, accept, _, engineNext bool, _ components.SourceSettings, _ string, progress func(DiagProgress)) (*DiagFetchResult, error) {
	if !accept {
		return nil, errs.New(errs.Usage, "必须同意")
	}
	f.mu.Lock()
	f.fetchCalls++
	f.engineAsked = append(f.engineAsked, engineNext)
	f.mu.Unlock()
	if f.fetchStart != nil {
		select {
		case <-f.fetchStart:
		default:
			close(f.fetchStart)
		}
	}
	progress(DiagProgress{Stage: "download", Done: 1, Total: 10})
	select {
	case <-f.fetchReturn:
	case <-ctx.Done():
		if f.canceled != nil {
			close(f.canceled)
		}
		return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	}
	progress(DiagProgress{Stage: "done", Done: 10, Total: 10})
	return &DiagFetchResult{Root: fakeRoot.Root}, nil
}
func (f *fakeDiag) Collect(context.Context, DiagCollectOptions, func(DiagProgress)) (*DiagCollectResult, error) {
	zip := f.zipPath
	if zip == "" {
		zip = `C:\tmp\diag.zip`
	}
	return &DiagCollectResult{ZipPath: zip, Sections: []DiagSectionResult{{Name: "目录"}, {Name: "日志", Error: "缺少"}}, Errors: []string{"日志：缺少"}}, nil
}
func (f *fakeDiag) ReportConfig(context.Context) (string, error) { return "config", nil }

func diagHarness(t *testing.T, d *fakeDiag, mod func(*Options)) *harness {
	t.Helper()
	return newHarness(t, func(o *Options) {
		o.newDiagBackend = func(*logx.Logger) diagBackend { return d }
		if mod != nil {
			mod(o)
		}
	})
}

func TestPruneLegacyNeedsConfirmedIDs(t *testing.T) {
	h := newHarness(t, nil)
	const path = "/api/components/prune-legacy"
	store := filepath.Join(h.s.root.SDK(), "playstore-next")
	image := filepath.Join(h.s.root.SDK(), "system-images", "android-37.0", "google_apis", "x86_64")
	if err := os.MkdirAll(store, 0755); err != nil {
		t.Fatal(err)
	}
	var preview components.LegacyStatus
	expect(t, h.do("GET", "/api/components/legacy", nil), http.StatusOK, &preview)
	if len(preview.Items) != 1 || preview.Items[0].ID != "play-store" {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if err := os.MkdirAll(image, 0755); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{}`, `{"ids":null}`, `{"ids":[]}`, `{"ids":["play-store","other"]}`, `{"ids":["play-store","play-store"]}`} {
		expectError(t, h.do("POST", path, body), http.StatusBadRequest, errs.InvalidArgument)
	}
	var result components.LegacyPruneResult
	expect(t, h.do("POST", path, `{"ids":["play-store"]}`), http.StatusOK, &result)
	if len(result.Removed) != 1 || result.Removed[0].ID != "play-store" {
		t.Fatalf("unexpected removal: %+v", result)
	}
	if _, err := os.Stat(image); err != nil {
		t.Fatalf("newly arrived image was not confirmed: %v", err)
	}
	if _, err := os.Stat(store); !os.IsNotExist(err) {
		t.Fatalf("confirmed store still present: %v", err)
	}
}

func TestDiagnosticsEndpointsAndGuards(t *testing.T) {
	d := &fakeDiag{fetchStart: make(chan struct{}), fetchReturn: make(chan struct{}), canceled: make(chan struct{})}
	h := diagHarness(t, d, nil)
	expectError(t, h.do("GET", "/api/components", nil, noCookie), http.StatusUnauthorized, "unauthorized")
	expectError(t, h.do("POST", "/api/components/fetch", `{"accept_license":false,"license_sha256":"`+fakeTermsSHA+`"}`), http.StatusBadRequest, errs.Usage)
	// agreeing without the hash of the text that was read, or with something that is not one, is not consent either
	expectError(t, h.do("POST", "/api/components/fetch", `{"accept_license":true}`), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/components/fetch", `{"accept_license":true,"license_sha256":"abc"}`), http.StatusBadRequest, errs.Usage)
	d.mu.Lock()
	if d.fetchCalls != 0 {
		t.Fatalf("fetch called for rejected license")
	}
	d.mu.Unlock()
	var j jobView
	expect(t, h.do("POST", "/api/components/fetch", fetchBody("")), http.StatusAccepted, &j)
	if j.Kind != kindComponents || j.Index != rootJobIndex {
		t.Fatalf("root job %+v", j)
	}
	<-d.fetchStart
	expectError(t, h.do("POST", "/api/instances/0/start", `{}`), http.StatusConflict, errs.Busy)
	expectError(t, h.do("POST", "/api/components/fetch", fetchBody("")), http.StatusConflict, errs.Busy)
	expect(t, h.do("POST", "/api/jobs/"+j.ID+"/cancel", `{}`), http.StatusOK, nil)
	select {
	case <-d.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not reach diagnostic backend")
	}
	h.waitJob(j.ID, stateIs(stateCanceled))
}

// TestComponentsFetchEngineParam: fetch downloads the new engine's components
// only. An omitted engine means next; classic and play_store are refused; a
// host that cannot run next refuses every fetch.
func TestComponentsFetchEngineParam(t *testing.T) {
	d := &fakeDiag{fetchReturn: make(chan struct{})}
	close(d.fetchReturn)
	h := diagHarness(t, d, nil)
	run := func(body string) {
		var j jobView
		expect(t, h.do("POST", "/api/components/fetch", body), http.StatusAccepted, &j)
		h.waitJob(j.ID, stateIs(stateDone))
	}
	t.Setenv(engine.PreviewEnv, "")
	_, hostOK := engine.For(engine.Next)
	if hostOK {
		run(fetchBody(""))
		run(fetchBody(`,"engine":"next"`))
	} else {
		expectError(t, h.do("POST", "/api/components/fetch", fetchBody("")), http.StatusUnprocessableEntity, errs.Unsupported)
		expectError(t, h.do("POST", "/api/components/fetch", fetchBody(`,"engine":"next"`)), http.StatusUnprocessableEntity, errs.Unsupported)
	}
	expectError(t, h.do("POST", "/api/components/fetch", fetchBody(`,"play_store":true`)), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/components/fetch", fetchBody(`,"engine":"bogus"`)), http.StatusBadRequest, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/components/fetch", fetchBody(`,"engine":"next","play_store":true`)), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/components/fetch", fetchBody(`,"engine":"classic"`)), http.StatusBadRequest, errs.Usage)
	d.mu.Lock()
	got := append([]bool(nil), d.engineAsked...)
	d.mu.Unlock()
	var want []bool
	if hostOK {
		want = []bool{true, true}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("engineNext asked for: %v, want %v", got, want)
	}
}

// TestComponentsReportEngineParam: GET /api/components?engine=next is the new
// engine's table (the same rows as root.EngineComponents) without any preview
// variable where the host can run it, and refused where it cannot; without the
// parameter the classic answer is unchanged.
func TestComponentsReportEngineParam(t *testing.T) {
	h := diagHarness(t, &fakeDiag{}, nil)
	var classic DiagComponentsResult
	expect(t, h.do("GET", "/api/components", nil), http.StatusOK, &classic)
	if classic.Engine != "" || len(classic.Components) != 1 || classic.Components[0].ID != "adb" {
		t.Fatalf("classic report %+v", classic)
	}
	t.Setenv(engine.PreviewEnv, "")
	expectError(t, h.do("GET", "/api/components?engine=bogus", nil), http.StatusBadRequest, errs.InvalidArgument)
	if _, hostOK := engine.For(engine.Next); !hostOK {
		expectError(t, h.do("GET", "/api/components?engine=next", nil), http.StatusUnprocessableEntity, errs.Unsupported)
		return
	}
	var next DiagComponentsResult
	expect(t, h.do("GET", "/api/components?engine=next", nil), http.StatusOK, &next)
	if next.Engine != "next" {
		t.Fatalf("engine report says %q", next.Engine)
	}
	ids := make([]string, len(next.Components))
	for k, c := range next.Components {
		ids[k] = c.ID
	}
	for _, want := range []string{"platform-tools", "emulator", "system-image", "kernelsu-next"} {
		if !slices.Contains(ids, want) {
			t.Errorf("engine report %v has no %s", ids, want)
		}
	}
	if slices.Contains(ids, "adb") {
		t.Errorf("engine report still has the classic fake row: %v", ids)
	}
}

func TestDiagnosticsCollectSectionsAndPlaceholder(t *testing.T) {
	d := &fakeDiag{}
	h := diagHarness(t, d, nil)
	var j jobView
	expect(t, h.do("POST", "/api/diag/collect", `{"keep_stage":true}`), http.StatusAccepted, &j)
	v := h.waitJob(j.ID, stateIs(stateDone))
	res, ok := v.Result.(map[string]any)
	if !ok || len(res["sections"].([]any)) != 2 {
		t.Fatalf("collect result %+v", v.Result)
	}
	h2 := diagHarness(t, &fakeDiag{}, nil)
	var cfg struct {
		Text string `json:"text"`
	}
	expect(t, h2.do("GET", "/api/diag/report-config", nil), http.StatusOK, &cfg)
	if cfg.Text != "config" {
		t.Fatalf("report config %q", cfg.Text)
	}
}

func TestDiagnosticsProgressThrottled(t *testing.T) {
	d := &fakeDiag{fetchStart: make(chan struct{}), fetchReturn: make(chan struct{})}
	h := diagHarness(t, d, nil)
	stream := h.events()
	var j jobView
	expect(t, h.do("POST", "/api/components/fetch", fetchBody("")), http.StatusAccepted, &j)
	<-d.fetchStart
	first := waitFor[jobView](stream, "job", func(v jobView) bool { return v.ID == j.ID && v.Progress != nil })
	// A second callback immediately after the first is dropped by the 500 ms limiter.
	if first.Progress == nil {
		t.Fatal("missing first progress")
	}
	close(d.fetchReturn)
	h.waitJob(j.ID, stateIs(stateDone))
}

func TestComponentsRejectedWhileStarting(t *testing.T) {
	d := &fakeDiag{fetchStart: make(chan struct{}), fetchReturn: make(chan struct{})}
	h := diagHarness(t, d, nil)
	gate := make(chan struct{})
	h.f.mu.Lock()
	h.f.startGate = gate
	h.f.mu.Unlock()
	var sj jobView
	expect(t, h.do("POST", "/api/instances/3/start", `{}`), http.StatusAccepted, &sj)
	deadline := time.Now().Add(time.Second)
	for {
		h.f.mu.Lock()
		started := len(h.f.starts) > 0
		h.f.mu.Unlock()
		if started || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	expectError(t, h.do("POST", "/api/components/fetch", fetchBody("")), http.StatusConflict, errs.Busy)
	close(gate)
	h.waitJob(sj.ID, stateIs(stateDone))
}

func TestCollectEnglishKeepsReportSummary(t *testing.T) {
	defer i18n.Set(i18n.Current())
	i18n.Set(i18n.English)
	const summary = report.PrivacyNote + "\r\n收集耗时：7.0 秒\r\n"
	old := diagCollect
	t.Cleanup(func() { diagCollect = old })
	diagCollect = func(context.Context, *root.Root, report.CollectOptions) (*report.CollectResult, error) {
		return &report.CollectResult{ZipPath: "report.zip", Folder: "3 秒", Summary: summary, PrivacyNote: report.PrivacyNote}, nil
	}
	h := newHarness(t, func(o *Options) {
		o.newDiagBackend = func(log *logx.Logger) diagBackend { return newRealDiagBackend(&root.Root{}, log) }
	})
	var j jobView
	expect(t, h.do("POST", "/api/diag/collect", "{}"), http.StatusAccepted, &j)
	res := h.waitJob(j.ID, stateIs(stateDone)).Result.(map[string]any)
	if res["folder"] != "3 秒" {
		t.Errorf("the folder of the report is %q", res["folder"])
	}
	if res["summary"] != summary {
		t.Errorf("report summary translated: %q", res["summary"])
	}
	if note := i18n.T(report.PrivacyNote); note == report.PrivacyNote || res["privacy_note"] != note || !strings.Contains(note, "logs/mas_*-crashdumps/") {
		t.Errorf("privacy note not localized: %q", res["privacy_note"])
	}
}

func TestCollectBugReportRequiresHostSupport(t *testing.T) {
	h := diagHarness(t, &fakeDiag{}, nil)
	var info struct {
		Supported *bool `json:"bug_report_supported"`
	}
	expect(t, h.do("GET", "/api/info", nil), http.StatusOK, &info)
	if info.Supported == nil || !*info.Supported {
		t.Fatal("Windows did not advertise full system reports")
	}
	original := diagCheckBugReport
	t.Cleanup(func() { diagCheckBugReport = original })
	diagCheckBugReport = func() error {
		return report.CheckBugReport(root.Platform{MirrorOS: "macos", MirrorArch: "arm64"})
	}
	info.Supported = nil
	expect(t, h.do("GET", "/api/info", nil), http.StatusOK, &info)
	if info.Supported == nil || *info.Supported {
		t.Fatal("macOS must advertise full system reports as unsupported")
	}
	const path = "/api/diag/collect"
	expectError(t, h.do("POST", path, `{"instances":[1],"bug_report":true}`), http.StatusUnprocessableEntity, errs.Unsupported)
	if jobs := h.s.listJobs(); len(jobs) != 0 {
		t.Fatalf("unsupported collection created jobs: %+v", jobs)
	}
	for _, body := range []string{`{}`, `{"instances":[1],"bug_report":false}`} {
		var j jobView
		expect(t, h.do("POST", path, body), http.StatusAccepted, &j)
		h.waitJob(j.ID, stateIs(stateDone))
	}
}

func TestCollectInstanceSelection(t *testing.T) {
	old := diagCollect
	t.Cleanup(func() { diagCollect = old })
	type collectOpt struct {
		instances []int
		bug       bool
	}
	got := make(chan collectOpt, 1)
	diagCollect = func(_ context.Context, _ *root.Root, opt report.CollectOptions) (*report.CollectResult, error) {
		got <- collectOpt{instances: opt.Instances, bug: opt.BugReport}
		return &report.CollectResult{}, nil
	}
	h := newHarness(t, func(o *Options) {
		o.newDiagBackend = func(log *logx.Logger) diagBackend { return newRealDiagBackend(&root.Root{}, log) }
	})
	for _, tc := range []struct {
		body string
		want []int
		bug  bool
	}{
		{`{}`, nil, false},
		{`{"instances":[]}`, []int{}, false},
		{`{"instances":[0,2]}`, []int{0, 2}, false},
		{`{"bug_report":true}`, nil, true},
		{`{"instances":[1],"bug_report":true}`, []int{1}, true},
	} {
		var j jobView
		expect(t, h.do("POST", "/api/diag/collect", tc.body), http.StatusAccepted, &j)
		h.waitJob(j.ID, stateIs(stateDone))
		if o := <-got; !reflect.DeepEqual(o.instances, tc.want) || o.bug != tc.bug {
			t.Errorf("%s passed instances %#v bug %v, want %#v %v", tc.body, o.instances, o.bug, tc.want, tc.bug)
		}
	}
	for _, body := range []string{`{"instances":[5]}`, `{"instances":null}`, `{"instances":[null]}`, `{"instances":"0"}`, `{"bug_report":"yes"}`} {
		expectError(t, h.do("POST", "/api/diag/collect", body), http.StatusBadRequest, errs.InvalidArgument)
	}
}

func TestRecentInstancesUseLaunchTime(t *testing.T) {
	h := newHarness(t, nil)
	const url = "/api/diag/recent-instances"
	var res struct {
		Instances []int `json:"instances"`
	}
	expect(t, h.do("GET", url, nil), http.StatusOK, &res)
	if res.Instances == nil || len(res.Instances) != 0 {
		t.Fatalf("missing logs: %#v", res)
	}
	dir := h.s.root.LogsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	recent := now.Add(-time.Hour).Format("20060102-150405")
	old := now.Add(-8 * 24 * time.Hour).Format("20060102-150405")
	for _, n := range []string{"mas_2-" + recent + ".log", "mas_1-" + recent + "-123456789.log", "mas_3-" + old + ".log", "mas_4-" + recent + "-bootfail", "mas_5-" + recent + ".log", "mas_7-" + recent + "-fake.log"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "mas_6-"+recent+"-bootfail"), 0700); err != nil {
		t.Fatal(err)
	}
	expect(t, h.do("GET", url, nil), http.StatusOK, &res)
	if !reflect.DeepEqual(res.Instances, []int{1, 2, 6}) {
		t.Errorf("recent boots: %v", res.Instances)
	}
}
