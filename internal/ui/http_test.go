//go:build windows

package ui

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"modavd/internal/emu"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/testutil"
	"modavd/internal/usage"
)

func TestLoginCookieFlow(t *testing.T) {
	h := newHarness(t, nil)

	resp := h.do("GET", "/?t="+testToken, nil, noCookie)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		t.Fatalf("login: status %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	set := resp.Header.Get("Set-Cookie")
	for _, want := range []string{h.s.cookieName() + "=" + testToken, "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(set, want) {
			t.Errorf("Set-Cookie %q lacks %q", set, want)
		}
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies %v", cookies)
	}

	// the cookie from the login opens the API
	var info struct {
		Version  string       `json:"version"`
		Protocol int          `json:"protocol"`
		Root     emu.RootInfo `json:"root"`
	}
	expect(t, h.do("GET", "/api/info", nil, noCookie, withHeader("Cookie", cookies[0].Name+"="+cookies[0].Value)),
		http.StatusOK, &info)
	if info.Version == "" || info.Protocol == 0 || info.Root.Root != fakeRoot.Root || info.Root.Build != 35 || info.Root.BuildID != "mas-35" {
		t.Fatalf("info %+v", info)
	}

	// a wrong token still lands on the page, without a cookie
	resp = h.do("GET", "/?t=wrong", nil, noCookie)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("wrong token: status %d, Set-Cookie %q", resp.StatusCode, resp.Header.Get("Set-Cookie"))
	}
}

func TestStorageUsage(t *testing.T) {
	h := newHarness(t, nil)
	expectError(t, h.do("GET", "/api/usage", nil, noCookie), http.StatusUnauthorized, "unauthorized")
	var first, second usage.Result
	expect(t, h.do("GET", "/api/usage", nil), http.StatusOK, &first)
	if err := os.MkdirAll(h.s.root.LogsDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.s.root.LogsDir(), "sample"), make([]byte, 8192), 0600); err != nil {
		t.Fatal(err)
	}
	expect(t, h.do("GET", "/api/usage", nil), http.StatusOK, &second)
	if second.LogsBytes <= first.LogsBytes || second.FreeBytes == nil || second.Instances == nil {
		t.Fatalf("usage %+v -> %+v", first, second)
	}
}

func TestRejections(t *testing.T) {
	h := newHarness(t, nil)
	port := strconv.Itoa(h.s.port)

	expectError(t, h.do("GET", "/api/info", nil, noCookie), http.StatusUnauthorized, "unauthorized")
	expectError(t, h.do("GET", "/api/events", nil, noCookie), http.StatusUnauthorized, "unauthorized")
	expectError(t, h.do("GET", "/api/info", nil, withHeader("Cookie", h.s.cookieName()+"=nope")), http.StatusUnauthorized,
		"unauthorized")

	// DNS rebinding: a foreign name pointing at 127.0.0.1, or our name with another port
	expectError(t, h.do("GET", "/api/info", nil, withHost("evil.example:"+port)), http.StatusForbidden, "forbidden")
	expectError(t, h.do("GET", "/api/info", nil, withHost("127.0.0.1:1")), http.StatusForbidden, "forbidden")
	expectError(t, h.do("GET", "/", nil, withHost("evil.example:"+port)), http.StatusForbidden, "forbidden")
	expect(t, h.do("GET", "/api/info", nil, withHost("localhost:"+port)), http.StatusOK, nil)

	// non-GET needs our own Origin
	expectError(t, h.do("POST", "/api/instances", "{}", withHeader("Origin", "")), http.StatusForbidden, "forbidden")
	expectError(t, h.do("POST", "/api/instances", "{}", withHeader("Origin", "http://evil.example")),
		http.StatusForbidden, "forbidden")
	expectError(t, h.do("POST", "/api/instances", "{}", withHeader("Origin", "http://127.0.0.1:1")),
		http.StatusForbidden, "forbidden")
	expect(t, h.do("POST", "/api/instances", "{}", withHeader("Origin", "http://localhost:"+port)),
		http.StatusAccepted, nil)

	// unknown API paths answer in JSON too
	expectError(t, h.do("GET", "/api/nothing", nil), http.StatusNotFound, errs.NotFound)
}

func TestErrorStatusMapping(t *testing.T) {
	h := newHarness(t, nil)
	cases := map[string]int{
		errs.Usage: 400, errs.InvalidArgument: 400, errs.NotFound: 404, errs.Busy: 409, errs.AlreadyExists: 409,
		errs.PortConflict: 409, errs.NotReady: 422, errs.PrecheckFailed: 422, errs.Unsupported: 422,
		errs.Canceled: 499, errs.LaunchFailed: 502, errs.InsufficientMemory: 502, errs.ProxyUnavailable: 502, errs.Timeout: 504, errs.Internal: 500,
		errs.MetadataUnreadable: 500, errs.NotImplemented: 500,
	}
	for code, status := range cases {
		h.f.mu.Lock()
		h.f.infoErr[3] = errs.New(code, "测试错误 "+code).WithAdvice("建议 " + code)
		h.f.mu.Unlock()
		e := expectError(t, h.do("GET", "/api/instances/3", nil), status, code)
		if e.Message != "测试错误 "+code || e.Advice != "建议 "+code || e.Details != nil {
			t.Errorf("%s: body %+v", code, e)
		}
	}
	// details (a failed boot's guest state, ModAVD/ModAVD#79), also of an error wrapped around the one that has them
	h.f.mu.Lock()
	h.f.infoErr[3] = errs.Wrap(errs.Timeout, errs.WithDetail(errs.New(errs.Timeout, "启动超时"), errs.BootDiagDir,
		`D:\r\logs\mas_3-20261104-100000-bootfail`), "外层")
	h.f.mu.Unlock()
	if e := expectError(t, h.do("GET", "/api/instances/3", nil), 504, errs.Timeout); e.Details[errs.BootDiagDir] !=
		`D:\r\logs\mas_3-20261104-100000-bootfail` {
		t.Errorf("details: %+v", e)
	}
	// a plain Go error is internal
	h.f.mu.Lock()
	h.f.infoErr[3] = io.ErrUnexpectedEOF
	h.f.mu.Unlock()
	expectError(t, h.do("GET", "/api/instances/3", nil), 500, errs.Internal)

	// bad indexes never reach emu
	for _, bad := range []string{"5", "10", "x", "mas_3", "-1"} {
		expectError(t, h.do("GET", "/api/instances/"+bad, nil), 400, errs.InvalidArgument)
	}
}

func TestCreateHTTPDefaultEngine(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "")
	for _, tc := range []struct {
		name, body string
		want       engine.Kind
	}{
		{"omitted", "{}", engine.Next},
		{"explicit next", `{"engine":"next"}`, engine.Next},
		{"empty engine", `{"engine":""}`, engine.Next},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			var j jobView
			expect(t, h.do("POST", "/api/instances", tc.body), http.StatusAccepted, &j)
			h.waitJob(j.ID, stateIs(stateDone))
			h.f.mu.Lock()
			defer h.f.mu.Unlock()
			if len(h.f.created) != 1 || h.f.created[0].Engine != tc.want {
				t.Fatalf("create requests: %+v; want engine %s", h.f.created, tc.want)
			}
		})
	}
	t.Run("explicit classic is refused", func(t *testing.T) {
		h := newHarness(t, nil)
		expectError(t, h.do("POST", "/api/instances", `{"engine":"classic"}`), http.StatusBadRequest, errs.Usage)
		h.f.mu.Lock()
		defer h.f.mu.Unlock()
		if len(h.f.created) != 0 {
			t.Fatalf("created %+v", h.f.created)
		}
	})
}

func TestCreateUpdateDelete(t *testing.T) {
	h := newHarness(t, nil)

	// create is a job (its setup boots the instance for minutes); one without an index gets it picked at once, so the
	// job (and its card) belongs to that instance from the start
	create := func(body any) jobView {
		t.Helper()
		var v jobView
		expect(t, h.do("POST", "/api/instances", body), http.StatusAccepted, &v)
		if v.Kind != kindCreate {
			t.Fatalf("create job %+v", v)
		}
		return h.waitJob(v.ID, stateIs(stateDone))
	}
	j := create(map[string]any{"title": "测试机", "index": 2, "memory_mb": 4096, "cpu": 4, "data_partition_gb": 32, "fps": 30, "resolution": 720, "dpi": 320, "orientation": "portrait"})
	if res, _ := j.Result.(map[string]any); j.Index != 2 || res["title"] != "测试机" {
		t.Fatalf("created %+v", j)
	}
	auto1, auto2 := create("{}"), create(nil)
	if auto1.Index < 0 || auto2.Index < 0 || auto1.Index == auto2.Index {
		t.Fatalf("jobs of creates without index: %+v / %+v", auto1, auto2)
	}
	var rj jobView
	expect(t, h.do("POST", "/api/instances/3/resume", "{}"), http.StatusAccepted, &rj)
	h.waitJob(rj.ID, stateIs(stateDone))
	h.f.mu.Lock()
	c := h.f.created
	h.f.mu.Unlock()
	if len(c) != 4 {
		t.Fatalf("creates %d", len(c))
	}
	r := c[0]
	if r.Title != "测试机" || *r.Index != 2 || *r.MemoryMB != 4096 || *r.CPU != 4 || *r.DataPartitionGB != 32 || *r.FPS != 30 || r.Resolution == nil || *r.Resolution != 720 ||
		r.DPI == nil || *r.DPI != 320 || r.Orientation == nil || *r.Orientation != "portrait" || r.Progress == nil || r.Resume {
		t.Fatalf("create request %+v", r)
	}
	if r := c[1]; r.Title != "" || r.Index == nil || *r.Index != auto1.Index || r.MemoryMB != nil || r.CPU != nil || r.DataPartitionGB != nil || r.FPS != nil || r.Resolution != nil {
		t.Fatalf("empty create request %+v", r)
	}
	if r := c[3]; !r.Resume || r.Engine != "" || r.Index == nil || *r.Index != 3 {
		t.Fatalf("resume request %+v", r)
	}

	if e := expectError(t, h.do("POST", "/api/instances", `{"memory":4096}`), 400, errs.Usage); !strings.Contains(e.Message, "memory") {
		t.Errorf("unknown field message %q", e.Message)
	}
	if e := expectError(t, h.do("POST", "/api/instances", `{"memory_mb":"6G"}`), 400, errs.InvalidArgument); !strings.Contains(e.Message, "memory_mb") {
		t.Errorf("type error message %q", e.Message)
	}
	expectError(t, h.do("POST", "/api/instances", `{"cpu":4.5}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/instances", `{"cpu":`), 400, errs.Usage)
	expectError(t, h.do("POST", "/api/instances", `[]`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/instances", `{} {}`), 400, errs.Usage)
	expectError(t, h.do("POST", "/api/instances", `{}`, withHeader("Content-Type", "text/plain")), 400, errs.Usage)

	// update
	expectError(t, h.do("PATCH", "/api/instances/2", "{}"), 400, errs.Usage)
	var up emu.UpdateResult
	expect(t, h.do("PATCH", "/api/instances/2", `{"fps":30,"resolution":1080,"dpi":0,"orientation":"landscape"}`), http.StatusOK, &up)
	if up.Applied["fps"] != float64(30) {
		t.Fatalf("update result %+v", up)
	}
	expect(t, h.do("PATCH", "/api/instances/2", `{"title":"新名字","memory_mb":8192,"cpu":8}`), http.StatusOK, nil)
	expect(t, h.do("PATCH", "/api/instances/2", `{"data_partition_gb":96}`), http.StatusOK, nil)
	expectError(t, h.do("PATCH", "/api/instances/9", `{"fps":30}`), 404, errs.NotFound)
	h.f.mu.Lock()
	u := h.f.updated
	h.f.mu.Unlock()
	if len(u) != 4 || u[0].Resolution == nil || *u[0].Resolution != 1080 || *u[0].FPS != 30 || u[0].Title != nil || u[0].MemoryMB != nil || u[0].CPU != nil ||
		u[0].DataPartitionGB != nil || u[0].DPI == nil || *u[0].DPI != 0 || u[0].Orientation == nil || *u[0].Orientation != "landscape" {
		t.Fatalf("update requests %+v", u)
	}
	if *u[1].Title != "新名字" || *u[1].MemoryMB != 8192 || *u[1].CPU != 8 || u[1].FPS != nil {
		t.Fatalf("update request %+v", u[1])
	}
	if u[2].DataPartitionGB == nil || *u[2].DataPartitionGB != 96 || u[2].FPS != nil {
		t.Fatalf("update request %+v", u[2])
	}

	// delete
	expectError(t, h.do("DELETE", "/api/instances/2", nil), 400, errs.Usage)
	expectError(t, h.do("DELETE", "/api/instances/2?confirm=yes", nil), 400, errs.Usage)
	var del emu.DeleteResult
	expect(t, h.do("DELETE", "/api/instances/2?confirm=1", nil), http.StatusOK, &del)
	if del.Index != 2 || del.Name != "mas_2" {
		t.Fatalf("delete result %+v", del)
	}
	expectError(t, h.do("DELETE", "/api/instances/2?confirm=1", nil), 404, errs.NotFound)
}

func TestResumeStorageRemoval(t *testing.T) {
	h := newHarness(t, nil)
	const path = "/api/instances/3?"
	expectError(t, h.do("DELETE", path+"resume_storage=1", nil), 400, errs.Usage)
	for _, malformed := range []string{"confirm=1&resume_storage=1;bad", "confirm=1&resume_storage=%", "confirm=1&confirm=0"} {
		expectError(t, h.do("DELETE", path+malformed, nil), 400, errs.Usage)
	}
	for _, mode := range []string{"", "0", "yes", "1&resume_storage=1"} {
		expectError(t, h.do("DELETE", path+"confirm=1&resume_storage="+mode, nil), 400, errs.InvalidArgument)
	}
	const confirmed = path + "confirm=1&resume_storage=1"
	expectError(t, h.do("DELETE", confirmed, nil), 422, errs.NotReady)
	h.f.mu.Lock()
	in := h.f.instances[3]
	in.StorageUnavailable, in.StorageRemoving = true, true
	h.f.instances[3] = in
	h.f.mu.Unlock()
	release, err := h.s.beginInstanceAction(kindForgetStorage, 3)
	if err != nil {
		t.Fatal(err)
	}
	expectError(t, h.do("DELETE", confirmed, nil), 409, errs.Busy)
	release()
	var del emu.DeleteResult
	expect(t, h.do("DELETE", confirmed, nil), http.StatusOK, &del)
	if del.Index != 3 || del.Name != "mas_3" {
		t.Fatalf("delete result %+v", del)
	}
}

func TestResumePendingRemoval(t *testing.T) {
	h := newHarness(t, nil)
	const path = "/api/instances/3?confirm=1&resume_storage="
	id := strings.Repeat("c", 64)
	h.f.mu.Lock()
	in := h.f.instances[3]
	in.StorageUnavailable, in.StorageRemoving, in.DeletePendingID = true, true, id
	h.f.instances[3] = in
	h.f.mu.Unlock()
	for _, mode := range []string{"pending.", "pending.abc", "pending." + id + "&resume_storage=1"} {
		expectError(t, h.do("DELETE", path+mode, nil), 400, errs.InvalidArgument)
	}
	for _, mode := range []string{"1", "local." + id, "pending." + strings.Repeat("d", 64)} {
		expectError(t, h.do("DELETE", path+mode, nil), 422, errs.NotReady)
	}
	var del emu.DeleteResult
	expect(t, h.do("DELETE", path+"pending."+id, nil), http.StatusOK, &del)
	if del.Index != 3 {
		t.Fatalf("delete result %+v", del)
	}
}

func TestResumeLocalRemoval(t *testing.T) {
	h := newHarness(t, nil)
	const path = "/api/instances/3?confirm=1&resume_storage="
	id := strings.Repeat("a", 64)
	local := "local." + id
	for _, value := range []string{"local.", "local.bad", "local." + strings.Repeat("z", 64), local + "&resume_storage=1"} {
		expectError(t, h.do("DELETE", path+value, nil), 400, errs.InvalidArgument)
	}
	// An old confirmation must not remove a newly registered instance.
	expectError(t, h.do("DELETE", path+local, nil), 422, errs.NotReady)
	h.f.mu.Lock()
	in := h.f.instances[3]
	in.StorageUnavailable, in.StorageRemoving, in.LocalRemovalID = true, true, id
	h.f.instances[3] = in
	h.f.mu.Unlock()
	expectError(t, h.do("DELETE", path+"1", nil), 422, errs.NotReady)
	expectError(t, h.do("DELETE", path+"local."+strings.Repeat("b", 64), nil), 422, errs.NotReady)
	var del emu.DeleteResult
	expect(t, h.do("DELETE", path+local, nil), http.StatusOK, &del)
	if del.Index != 3 {
		t.Fatalf("delete result %+v", del)
	}
}

func TestForgetStorage(t *testing.T) {
	h := newHarness(t, nil)
	h.f.mu.Lock()
	in := h.f.instances[3]
	in.StorageUnavailable, in.StorageRootMoved = true, true
	h.f.instances[3] = in
	h.f.mu.Unlock()

	const path = "/api/instances/3/forget-storage"
	const confirmed = `{"confirm_forget_storage":true}`
	for _, body := range []string{"", `{}`, `{"confirm":true}`, `{"confirm_forget_storage":false}`} {
		expectError(t, h.do("POST", path+"?confirm=1", body), 400, errs.Usage)
	}
	expectError(t, h.do("POST", path, `{"confirm_forget_storage":"true"}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", path, `{"confirm_forget_storage":true,"delete":true}`), 400, errs.Usage)
	expectError(t, h.do("DELETE", "/api/instances/3", confirmed), 400, errs.Usage)
	expectError(t, h.do("POST", "/api/instances/5/forget-storage", confirmed), 400, errs.InvalidArgument)

	release, err := h.s.beginInstanceAction(kindDelete, 3)
	if err != nil {
		t.Fatal(err)
	}
	expectError(t, h.do("POST", path, confirmed), 409, errs.Busy)
	release()

	release, err = h.s.beginInstanceAction(kindForgetStorage, 3)
	if err != nil {
		t.Fatal(err)
	}
	expectError(t, h.do("DELETE", "/api/instances/3?confirm=1", nil), 409, errs.Busy)
	release()

	var list instanceList
	expect(t, h.do("GET", "/api/instances", nil), 200, &list)
	if len(list.Instances) != 2 || !list.Instances[0].StorageUnavailable || !list.Instances[0].StorageRootMoved {
		t.Fatalf("list before forgetting: %+v", list.Instances)
	}
	h.s.shots.mu.Lock()
	h.s.shots.entry(3)
	h.s.shots.mu.Unlock()

	var result forgetStorageResult
	expect(t, h.do("POST", path, confirmed), 200, &result)
	if result.Index != 3 {
		t.Fatalf("forget result %+v", result)
	}
	if _, ok := h.s.hub.cachedInstance(3, time.Minute); ok {
		t.Error("forgotten instance still in list cache")
	}
	h.s.shots.mu.Lock()
	shot := h.s.shots.by[3]
	h.s.shots.mu.Unlock()
	if shot != nil {
		t.Error("forgotten instance still in screenshot cache")
	}
	expectError(t, h.do("GET", "/api/instances/3", nil), 404, errs.NotFound)
	expectError(t, h.do("POST", "/api/instances/4/forget-storage", confirmed), 422, errs.NotReady)
	expect(t, h.do("GET", "/api/instances/4", nil), 200, nil)
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if len(h.f.deleted) != 0 || len(h.f.forgotten) != 2 || h.f.forgotten[0] != 3 || h.f.forgotten[1] != 4 {
		t.Fatalf("delete calls %v, forget calls %v", h.f.deleted, h.f.forgotten)
	}
}

func TestCloneStorageMode(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{{"{}", false}, {`{"shared":false}`, false}, {`{"shared":true}`, true}} {
		h := newHarness(t, nil)
		h.f.put(3, emu.StatusOffline)
		var job jobView
		expect(t, h.do("POST", "/api/instances/3/clone", tc.body), http.StatusAccepted, &job)
		h.waitJob(job.ID, stateIs(stateDone))
		h.f.mu.Lock()
		got := h.f.cloneShared
		h.f.mu.Unlock()
		if got != tc.want {
			t.Fatalf("body=%s shared=%t", tc.body, got)
		}
	}
	h := newHarness(t, nil)
	expectError(t, h.do("POST", "/api/instances/3/clone", `{"shared":"true"}`), 400, errs.InvalidArgument)
}

// TestCloneUnsupported: a clone the engine refuses (the new engine's first
// version) is a job that fails with the reason; nothing is copied.
func TestCloneUnsupported(t *testing.T) {
	h := newHarness(t, nil)
	h.f.mu.Lock()
	h.f.cloneErr = errs.New(errs.Unsupported, "新引擎目前不支持复制实例")
	h.f.mu.Unlock()
	var v jobView
	expect(t, h.do("POST", "/api/instances/3/clone", "{}"), http.StatusAccepted, &v)
	done := h.waitJob(v.ID, stateIs(stateFailed))
	if done.Error == nil || done.Error.Code != errs.Unsupported ||
		!strings.Contains(done.Error.Message, "新引擎目前不支持复制实例") {
		t.Fatalf("failed clone job %+v", done)
	}
}

var testWeb = fstest.MapFS{
	"index.html":      {Data: []byte("<!doctype html><title>t</title>")},
	"app.js":          {Data: []byte("export {}")},
	"app.css":         {Data: []byte("body{}")},
	"js/view.mjs":     {Data: []byte("export {}")},
	"assets/icon.png": {Data: []byte("\x89PNG\r\n\x1a\n")},
	"assets/logo.svg": {Data: []byte("<svg/>")},
	"assets/x.woff2":  {Data: []byte("wOF2")},
	"data.bin":        {Data: []byte{1, 2, 3}},
	"dev/index.html":  {Data: []byte("<!doctype html><title>mock</title>")},
	"dev/mock.js":     {Data: []byte("export {}")},
}

const wantCSP = "default-src 'self'; img-src 'self' blob: data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

func TestStaticFiles(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.web = testWeb })

	types := map[string]string{
		"/":                "text/html; charset=utf-8",
		"/index.html":      "text/html; charset=utf-8",
		"/app.js":          "text/javascript; charset=utf-8",
		"/js/view.mjs":     "text/javascript; charset=utf-8",
		"/app.css":         "text/css; charset=utf-8",
		"/assets/icon.png": "image/png",
		"/assets/logo.svg": "image/svg+xml",
		"/assets/x.woff2":  "font/woff2",
		"/data.bin":        "application/octet-stream",
	}
	for path, ct := range types {
		resp := h.do("GET", path, nil, noCookie) // static files need no cookie
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: status %d", path, resp.StatusCode)
		}
		hd := resp.Header
		if hd.Get("Content-Type") != ct {
			t.Errorf("%s: Content-Type %q, want %q", path, hd.Get("Content-Type"), ct)
		}
		if hd.Get("Content-Security-Policy") != wantCSP || hd.Get("X-Content-Type-Options") != "nosniff" ||
			hd.Get("Referrer-Policy") != "no-referrer" || hd.Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: headers %v", path, hd)
		}
		if len(body) == 0 {
			t.Errorf("%s: empty body", path)
		}
	}

	// revalidation
	resp := h.do("GET", "/app.js", nil)
	resp.Body.Close()
	etag := resp.Header.Get("ETag")
	resp = h.do("GET", "/app.js", nil, withHeader("If-None-Match", etag))
	resp.Body.Close()
	if etag == "" || resp.StatusCode != http.StatusNotModified {
		t.Fatalf("ETag %q, conditional status %d", etag, resp.StatusCode)
	}

	for _, path := range []string{"/dev/", "/dev/index.html", "/dev/mock.js", "/missing.js", "/js/", "/API.md"} {
		resp := h.do("GET", path, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, resp.StatusCode)
		}
	}
	resp = h.do("POST", "/", "{}")
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /: status %d", resp.StatusCode)
	}
	// API responses carry the security headers too, and are never cached
	resp = h.do("GET", "/api/info", nil)
	resp.Body.Close()
	if resp.Header.Get("Content-Security-Policy") != wantCSP || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("API headers %v", resp.Header)
	}

	dev := newHarness(t, func(o *Options) { o.web = testWeb; o.Dev = true })
	for _, path := range []string{"/dev/", "/dev/mock.js"} {
		resp := dev.do("GET", path, nil)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Errorf("dev %s: status %d", path, resp.StatusCode)
		}
	}
}

func TestEmbeddedPage(t *testing.T) {
	h := newHarness(t, nil)
	if h.s.files["index.html"] == nil {
		t.Fatal("web/index.html is not embedded")
	}
	resp := h.do("GET", "/", nil, noCookie)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("GET /: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

// TestUpdateSettings: the settings' update part — read without going online, source and CDK saved (the CDK never
// comes back), installing left to the command line.
func TestUpdateSettings(t *testing.T) {
	t.Setenv("LOCALAPPDATA", testutil.TempDir(t))
	h := newHarness(t, nil)
	var v map[string]any
	expect(t, h.do("GET", "/api/update", nil), http.StatusOK, &v)
	if v["source"] != "github" || v["cdk_set"] != false || v["install_by_cli"] != true || v["can_install"] != false ||
		v["checking"] != false || v["handoff"] != nil {
		t.Fatalf("GET /api/update: %v", v)
	}
	resp := h.do("POST", "/api/update/settings", `{"source":"mirrorchyan","cdk":"cdk-xyz-0-7F2A"}`)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK || strings.Contains(body, "cdk-xyz") ||
		!strings.Contains(body, `"source":"mirrorchyan"`) || !strings.Contains(body, `"cdk_set":true`) || !strings.Contains(body, `"cdk_tail":"7F2A"`) {
		t.Fatalf("POST settings: %d %s", resp.StatusCode, body)
	}
	expect(t, h.do("POST", "/api/update/settings", `{"cdk":""}`), http.StatusOK, &v)
	if v["cdk_set"] != false || v["cdk_tail"] != "" || v["source"] != "mirrorchyan" {
		t.Fatalf("clear CDK: %v", v)
	}
	expectError(t, h.do("POST", "/api/update/settings", `{}`), 400, errs.Usage)
	expectError(t, h.do("POST", "/api/update/settings", `{"source":"ftp"}`), 400, errs.InvalidArgument)
	resp = h.do("POST", "/api/update/settings", `{"source":"github","github_token":"github_pat_fixture_428"}`)
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusOK || strings.Contains(body, "github_pat") ||
		!strings.Contains(body, `"github_token_set":true`) || !strings.Contains(body, `"github_token_tail":"_428"`) {
		t.Fatalf("POST GitHub token: unexpected response %d", resp.StatusCode)
	}
	expectError(t, h.do("POST", "/api/update/settings", `{"github_token":"token with spaces"}`), 400, errs.InvalidArgument)
	// four characters of a short one would be much of it
	expect(t, h.do("POST", "/api/update/settings", `{"github_token":"short_token"}`), http.StatusOK, &v)
	if v["github_token_set"] != true || v["github_token_tail"] != "" {
		t.Fatalf("short token: %v", v)
	}
	// Neither a valid address nor an invalid one containing credentials may come back.
	resp = h.do("POST", "/api/update/settings", `{"proxy":"127.0.0.1:7890"}`)
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusOK || strings.Contains(body, "127.0.0.1:7890") ||
		!strings.Contains(body, `"proxy_set":true`) || !strings.Contains(body, `"github_token_set":true`) {
		t.Fatalf("unexpected proxy response: %d", resp.StatusCode)
	}
	resp = h.do("POST", "/api/update/settings", `{"source":"mirrorchyan","proxy":"http://fixture@host:7890"}`)
	if body = readBody(t, resp); resp.StatusCode != http.StatusBadRequest || strings.Contains(body, "fixture") {
		t.Fatalf("invalid proxy response: %d", resp.StatusCode)
	}
	expect(t, h.do("GET", "/api/update", nil), http.StatusOK, &v)
	if v["proxy_set"] != true || v["source"] != "github" {
		t.Fatal("rejected settings changed the update source or proxy")
	}
	expect(t, h.do("POST", "/api/update/settings", `{"source":"mirrorchyan"}`), http.StatusOK, &v)
	if v["proxy_set"] != true {
		t.Fatal("source change lost the proxy")
	}
	if v["github_mirror_mode"] != "auto" {
		t.Fatal("expected automatic GitHub download fallback by default")
	}
	resp = h.do("POST", "/api/update/settings", `{"github_mirror":"https://test-mirror.invalid/packages/"}`)
	if body = readBody(t, resp); resp.StatusCode != http.StatusOK || strings.Contains(body, "test-mirror") ||
		!strings.Contains(body, `"github_mirror_mode":"custom"`) || !strings.Contains(body, `"proxy_set":true`) {
		t.Fatal("unexpected response after setting a custom mirror")
	}
	expectError(t, h.do("POST", "/api/update/settings", `{"github_mirror":"http://example.invalid/","proxy":""}`), 400, errs.InvalidArgument)
	expect(t, h.do("GET", "/api/update", nil), http.StatusOK, &v)
	if v["github_mirror_mode"] != "custom" || v["proxy_set"] != true {
		t.Fatal("invalid mirror changed the previous settings")
	}
	expect(t, h.do("POST", "/api/update/settings", `{"github_mirror":"off"}`), http.StatusOK, &v)
	if v["github_mirror_mode"] != "off" {
		t.Fatal("failed to disable mirrors")
	}
	expect(t, h.do("POST", "/api/update/settings", `{"github_mirror":""}`), http.StatusOK, &v)
	if v["github_mirror_mode"] != "auto" {
		t.Fatal("failed to restore automatic fallback")
	}
	expect(t, h.do("POST", "/api/update/settings", `{"proxy":""}`), http.StatusOK, &v)
	if v["proxy_set"] != false || v["source"] != "mirrorchyan" || v["github_token_set"] != true {
		t.Fatal("restoring automatic proxy changed other settings")
	}
	// the channel is the root's: it is saved on its own, and the user's settings stay
	if v["channel"] != "stable" {
		t.Fatalf("default channel: %v", v["channel"])
	}
	expectError(t, h.do("POST", "/api/update/settings", `{"channel":"nightly"}`), 400, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/update/settings", `{"channel":"beta","source":"github"}`), 400, errs.Usage)
	expect(t, h.do("POST", "/api/update/settings", `{"channel":"beta"}`), http.StatusOK, &v)
	if v["channel"] != "beta" || v["source"] != "mirrorchyan" {
		t.Fatalf("channel saved: %v", v)
	}
	expect(t, h.do("POST", "/api/update/settings", `{"channel":"stable"}`), http.StatusOK, &v)
	if v["channel"] != "stable" {
		t.Fatalf("back to releases: %v", v["channel"])
	}
	// a manager that cannot start itself again (no Options.Reopen) does not install
	expectError(t, h.do("POST", "/api/update/apply", `{}`), 422, errs.Unsupported)
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestErrorOutput(t *testing.T) {
	err := errs.Wrap(errs.Internal, errs.New(errs.Internal, "inner").WithOutput("raw\nlog"), "outside")
	e := localizeError(*newErrorBody(err))
	if e.Message != "outside" || e.Output != "raw\nlog" {
		t.Fatalf("%+v", e)
	}
}

func TestCustomResolution(t *testing.T) {
	h := newHarness(t, nil)
	var j jobView
	expect(t, h.do("POST", "/api/instances", `{"index":2,"width":1600,"height":900}`), http.StatusAccepted, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	expect(t, h.do("PATCH", "/api/instances/2", `{"width":1920,"height":1200}`), http.StatusOK, nil)
	for _, body := range []string{`{"width":1600}`, `{"height":900,"dpi":320}`, `{"width":1600,"height":900,"resolution":1080}`, `{"width":1601,"height":900}`} {
		expectError(t, h.do("POST", "/api/instances", body), 400, errs.InvalidArgument)
		expectError(t, h.do("PATCH", "/api/instances/2", body), 400, errs.InvalidArgument)
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if len(h.f.created) != 1 || len(h.f.updated) != 1 {
		t.Fatal("invalid request reached backend")
	}
	c, u := h.f.created[0], h.f.updated[0]
	if c.Resolution != nil || c.Size == nil || c.Size.Width != 1600 || c.Size.Height != 900 || u.Resolution != nil || u.Size == nil || u.Size.Width != 1920 || u.Size.Height != 1200 {
		t.Fatalf("create %v, update %v", c.Size, u.Size)
	}
}
