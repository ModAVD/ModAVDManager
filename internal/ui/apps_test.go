//go:build windows

package ui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/appicons"
	"modavd/internal/emu"
	"modavd/internal/errs"
)

type appsReply struct {
	Apps []appView `json:"apps"`
	At   string    `json:"at"`
}

func iconPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, appicons.IconEdge, appicons.IconEdge))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// guestIconList is what the guest command prints for these lines (package, system flag, name), each with the icon.
func guestIconList(icon []byte, apps ...[3]string) string {
	out := "WARNING: a line adb added\n"
	for _, a := range apps {
		out += "modavd-app\t" + a[0] + "\t" + a[1] + "\t" + base64.StdEncoding.EncodeToString([]byte(a[2])) + "\t" +
			base64.StdEncoding.EncodeToString(icon) + "\n"
	}
	return out + "modavd-apps-end"
}

// appReadings counts the readings the fake guest was asked for.
func appReadings(h *harness) int {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	n := 0
	for _, c := range h.f.shells {
		if c == appicons.Command() {
			n++
		}
	}
	return n
}

func (h *harness) apps(i string) appsReply {
	h.t.Helper()
	var v appsReply
	expect(h.t, h.do("GET", "/api/instances/"+i+"/apps", nil), http.StatusOK, &v)
	return v
}

func TestAppsAndIcons(t *testing.T) {
	h := newHarness(t, nil)
	icon := iconPNG(t)
	seedInstanceMeta(t, h, 3)
	h.f.put(3, emu.StatusOnline)
	h.f.mu.Lock()
	h.f.shellOut = guestIconList(icon, [3]string{"com.android.settings", "1", "设置"},
		[3]string{"com.example.zeta", "0", "Zeta"}, [3]string{"com.example.noname", "0", ""})
	h.f.mu.Unlock()
	st := h.events()

	// The first request answers at once with what is stored (nothing) and starts a reading.
	var raw map[string]any
	expect(t, h.do("GET", "/api/instances/3/apps", nil), http.StatusOK, &raw)
	if list, ok := raw["apps"].([]any); !ok || len(list) != 0 || raw["at"] != "" {
		t.Fatalf("before the first reading: %v", raw)
	}
	ev := waitFor(st, "apps", func(v struct {
		Index int `json:"index"`
	}) bool {
		return true
	})
	if ev.Index != 3 {
		t.Fatal(ev.Index)
	}
	h.s.apps.wg.Wait()
	got := h.apps("3")
	if _, err := time.Parse(time.RFC3339, got.At); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, a := range got.Apps {
		order = append(order, a.Package+"="+a.Name)
	}
	if want := []string{"com.example.noname=com.example.noname", "com.example.zeta=Zeta", "com.android.settings=设置"}; !slices.Equal(order, want) {
		t.Fatalf("apps: %v", order)
	}
	if !got.Apps[2].System || got.Apps[0].System || len(got.Apps[0].Icon) != 64 {
		t.Fatalf("apps: %+v", got.Apps)
	}

	resp := h.do("GET", "/api/app-icons/"+got.Apps[0].Icon, nil)
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Equal(data, icon) || resp.Header.Get("Content-Type") != "image/png" ||
		resp.Header.Get("Cache-Control") != "private, max-age=31536000, immutable" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(resp.StatusCode, len(data), resp.Header)
	}

	// Read once for this boot; off, the stored list is served and the guest is left alone.
	if n := appReadings(h); n != 1 {
		t.Fatal("readings:", n)
	}
	h.f.put(3, emu.StatusOffline)
	h.s.hub.dropCached()
	if off := h.apps("3"); !slices.Equal(off.Apps, got.Apps) || off.At != got.At {
		t.Fatal("off:", off)
	}
	h.s.apps.wg.Wait()
	if n := appReadings(h); n != 1 {
		t.Fatal("readings while off:", n)
	}
}

func TestAppsRequestsRefused(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOffline)
	if got := h.apps("3"); len(got.Apps) != 0 || got.At != "" {
		t.Fatal(got)
	}
	expectError(t, h.do("GET", "/api/instances/7/apps", nil), http.StatusNotFound, errs.NotFound)
	expectError(t, h.do("GET", "/api/instances/x/apps", nil), http.StatusBadRequest, errs.InvalidArgument)
	noCookie := withHeader("Cookie", "")
	expectError(t, h.do("GET", "/api/instances/3/apps", nil, noCookie), http.StatusUnauthorized, "unauthorized")
	expectError(t, h.do("GET", "/api/app-icons/"+strings.Repeat("a", 64), nil, noCookie), http.StatusUnauthorized, "unauthorized")
	for _, hash := range []string{strings.Repeat("a", 64), strings.Repeat("A", 64), "abc", "..%2F..%2Fmas-avd.json",
		"..%5C..%5Cmas-avd.json", "mas_3.json", ".lock"} {
		expectError(t, h.do("GET", "/api/app-icons/"+hash, nil), http.StatusNotFound, errs.NotFound)
	}
	for _, path := range []string{"/api/instances/3/apps", "/api/app-icons/" + strings.Repeat("a", 64)} {
		for _, method := range []string{"POST", "DELETE", "PUT"} {
			resp := h.do(method, path, nil)
			resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
				t.Error(method, path, resp.StatusCode)
			}
		}
	}
	if n := appReadings(h); n != 0 {
		t.Fatal("readings:", n)
	}
}

// One reading at a time per instance; what asks during it is served by one more reading afterwards.
func TestAppsOneReadingAtATime(t *testing.T) {
	h := newHarness(t, nil)
	seedInstanceMeta(t, h, 3)
	h.f.put(3, emu.StatusOnline)
	var running, most, asked atomic.Int32
	gate := make(chan struct{})
	out := guestIconList(nil, [3]string{"com.example.a", "0", "A"})
	h.f.mu.Lock()
	h.f.onShell = func(string) (*emu.ShellResult, error) {
		if n := running.Add(1); n > most.Load() {
			most.Store(n)
		}
		defer running.Add(-1)
		asked.Add(1)
		<-gate
		return &emu.ShellResult{Output: out}, nil
	}
	h.f.mu.Unlock()

	for range 5 {
		h.apps("3")
	}
	for asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if n := asked.Load(); n != 1 {
		t.Fatal("readings for five requests:", n)
	}
	for range 3 {
		h.s.refreshApps(3) // as after three installs
	}
	close(gate)
	h.s.apps.wg.Wait()
	if asked.Load() != 2 || most.Load() != 1 {
		t.Fatal("readings:", asked.Load(), "at once:", most.Load())
	}
}

// A reading that fails keeps the old list, and a request does not ask again at once.
func TestAppsFailureKeepsTheList(t *testing.T) {
	h := newHarness(t, nil)
	seedInstanceMeta(t, h, 3)
	h.f.put(3, emu.StatusOnline)
	h.f.mu.Lock()
	h.f.shellOut = guestIconList(nil, [3]string{"com.example.a", "0", "A"})
	h.f.mu.Unlock()
	h.apps("3")
	h.s.apps.wg.Wait()
	want := h.apps("3")
	if len(want.Apps) != 1 {
		t.Fatal(want)
	}
	for _, bad := range []struct {
		out  string
		code int
		err  error
	}{
		{out: "modavd-app\tcom.example.b\t0\t\t\n"}, // cut off
		{out: guestIconList(nil, [3]string{"com.example.b", "0", "B"}), code: 1},
		{out: "/system/bin/sh: app_process: not found", code: 127},
		{err: errs.New(errs.Timeout, "超时")},
	} {
		h.f.mu.Lock()
		h.f.shellOut, h.f.shellCode, h.f.shellErr = bad.out, bad.code, bad.err
		h.f.mu.Unlock()
		h.s.refreshApps(3)
		h.s.apps.wg.Wait()
		if got := h.apps("3"); !slices.Equal(got.Apps, want.Apps) || got.At != want.At {
			t.Fatal(bad.out, got)
		}
	}
	// A new boot whose reading fails: the next request waits before it tries again.
	h.s.apps.mu.Lock()
	h.s.apps.of(3).ok = time.Time{}
	h.s.apps.mu.Unlock()
	before := appReadings(h)
	h.apps("3")
	h.s.apps.wg.Wait()
	if n := appReadings(h); n != before {
		t.Fatal("asked again at once:", n-before)
	}
}

// A request answered "reading" is told when the reading ends, though the list is as before or could not be read: the
// page waits for that after installing an app that has no entry on the desktop.
func TestAppsReadingIsToldWhenOver(t *testing.T) {
	h := newHarness(t, nil)
	seedInstanceMeta(t, h, 3)
	h.f.put(3, emu.StatusOnline)
	h.f.mu.Lock()
	h.f.shellOut = guestIconList(nil, [3]string{"com.example.a", "0", "A"})
	h.f.mu.Unlock()
	h.apps("3")
	h.s.apps.wg.Wait()
	st := h.events()
	reading := func() bool {
		t.Helper()
		var v struct {
			Reading bool `json:"reading"`
		}
		expect(t, h.do("GET", "/api/instances/3/apps", nil), http.StatusOK, &v)
		return v.Reading
	}
	for _, fails := range []bool{false, true} {
		gate := make(chan struct{})
		h.f.mu.Lock()
		h.f.onShell = func(string) (*emu.ShellResult, error) {
			<-gate
			if fails {
				return nil, errs.New(errs.Timeout, "超时")
			}
			return &emu.ShellResult{Output: h.f.shellOut}, nil
		}
		h.f.mu.Unlock()
		h.s.refreshApps(3) // as after an install
		if !reading() {
			t.Fatal("not reading while the guest is asked")
		}
		close(gate)
		waitFor(st, "apps", func(v struct {
			Index int `json:"index"`
		}) bool {
			return v.Index == 3
		})
		h.s.apps.wg.Wait()
		if reading() {
			t.Fatal("still reading, failed:", fails)
		}
	}
}

// The start job, an install and an import each read the apps again.
func TestAppsReadAfterJobs(t *testing.T) {
	h := newHarness(t, nil)
	seedInstanceMeta(t, h, 3)
	h.f.put(3, emu.StatusOffline)
	h.f.mu.Lock()
	h.f.shellOut = guestIconList(nil, [3]string{"com.example.a", "0", "A"})
	h.f.mu.Unlock()
	want := 0
	run := func(path string, body any, opts ...reqOpt) {
		t.Helper()
		var j jobView
		expect(t, h.do("POST", path, body, opts...), http.StatusAccepted, &j)
		h.waitJob(j.ID, stateIs(stateDone))
		h.s.apps.wg.Wait()
		want++
		if n := appReadings(h); n != want {
			t.Fatalf("%s: %d readings, want %d", path, n, want)
		}
	}
	run("/api/instances/3/start", nil)
	h.f.put(3, emu.StatusOnline)
	h.s.hub.dropCached()
	body, ct := multipartBody(t, "apk", "game.apk", "PK fake")
	run("/api/instances/3/install", body, withHeader("Content-Type", ct))
	run("/api/instances/3/import-game", `{"player":"modavd","source":2,"games":[{"package":"example.game"}]}`)
	if got := h.apps("3"); len(got.Apps) != 1 {
		t.Fatal(got)
	}
}

// What comes or goes inside the guest is found when a fresh list is asked for, or when an app turns out to be gone.
func TestAppsReadAgain(t *testing.T) {
	h := newHarness(t, nil)
	seedInstanceMeta(t, h, 3)
	h.f.put(3, emu.StatusOnline)
	const path = "/api/instances/3/apps"
	guest := func(names ...string) {
		var apps [][3]string
		for _, n := range names {
			apps = append(apps, [3]string{"com.example." + n, "0", n})
		}
		h.f.mu.Lock()
		h.f.shellOut = guestIconList(nil, apps...)
		h.f.mu.Unlock()
	}
	ask := func(query string) {
		t.Helper()
		expect(t, h.do("GET", path+query, nil), http.StatusOK, nil)
		h.s.apps.wg.Wait()
	}
	later := func() { // the last reading was a while ago
		h.s.apps.mu.Lock()
		defer h.s.apps.mu.Unlock()
		a := h.s.apps.of(3)
		a.ok, a.failed = a.ok.Add(-appsAgain), a.failed.Add(-appsAgain)
	}
	listed := func(readings int, want ...string) {
		t.Helper()
		var got []string
		for _, a := range appicons.Load(h.s.root, 3).Apps {
			got = append(got, a.Name)
		}
		if n := appReadings(h); n != readings || !slices.Equal(got, want) {
			t.Fatalf("%d readings, want %d; apps %q, want %q", n, readings, got, want)
		}
	}
	guest("a")
	ask("")
	guest("a", "b")
	later()
	ask("")
	listed(1, "a")
	ask("?fresh=1")
	listed(2, "a", "b")
	ask("?fresh=1") // the menu opened and closed again and again
	listed(2, "a", "b")
	guest("b")
	expect(t, h.do("POST", "/api/instances/3/launch", `{"app":"com.example.missing"}`), http.StatusOK, nil)
	h.s.apps.wg.Wait()
	listed(3, "b")
	// an instance that is off is not asked
	h.f.put(3, emu.StatusOffline)
	h.s.hub.dropCached()
	later()
	ask("?fresh=1")
	listed(3, "b")
}

// An app is opened on a running instance as it runs: no start, no job.
func TestLaunchApp(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	const path = "/api/instances/3/launch"
	var got emu.LaunchResult
	expect(t, h.do("POST", path, `{"app":"com.example.app"}`), http.StatusOK, &got)
	if got.Instance != 3 || got.App == nil || !got.App.OK || got.App.State != emu.AppLaunched {
		t.Fatalf("%+v", got.App)
	}
	// one that cannot be opened is an answer, not an error
	got = emu.LaunchResult{}
	expect(t, h.do("POST", path, `{"app":"com.example.missing/.Main"}`), http.StatusOK, &got)
	if got.App == nil || got.App.OK || got.App.Code != errs.AppNotInstalled {
		t.Fatalf("%+v", got.App)
	}
	for _, body := range []any{`{}`, `{"app":""}`, `{"app":"app"}`, `{"app":"com.x;reboot"}`, `{"app":"com.x/.A$B"}`, `{"app":5}`} {
		expectError(t, h.do("POST", path, body), http.StatusBadRequest, errs.InvalidArgument)
	}
	expectError(t, h.do("POST", path, `{"launch":"com.example.app"}`), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/instances/7/launch", `{"app":"com.example.app"}`), http.StatusNotFound, errs.NotFound)
	expectError(t, h.do("POST", "/api/instances/4/launch", `{"app":"com.example.app"}`), http.StatusUnprocessableEntity, errs.Unsupported)
	expectError(t, h.do("POST", path, `{"app":"com.example.app"}`, withHeader("Cookie", "")), http.StatusUnauthorized, "unauthorized")

	h.f.mu.Lock()
	launches, starts := slices.Clone(h.f.launches), len(h.f.starts)
	h.f.mu.Unlock()
	if want := []string{"3 com.example.app", "3 com.example.missing/.Main", "7 com.example.app", "4 com.example.app"}; !slices.Equal(launches, want) || starts != 0 {
		t.Fatalf("launches %q, starts %d", launches, starts)
	}
	var jobs struct{ Jobs []jobView }
	expect(t, h.do("GET", "/api/jobs", nil), http.StatusOK, &jobs)
	if len(jobs.Jobs) != 0 {
		t.Fatalf("a job began: %+v", jobs.Jobs)
	}
}

// Another job on the instance keeps it from being opened; opening one keeps nothing from the instance.
func TestLaunchAppAndJobs(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(4, emu.StatusOnline)
	gate := make(chan struct{})
	h.f.mu.Lock()
	h.f.startGate, h.f.launchGate = gate, gate
	h.f.mu.Unlock()
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/start", nil), http.StatusAccepted, &j)
	expectError(t, h.do("POST", "/api/instances/3/launch", `{"app":"com.example.app"}`), http.StatusConflict, errs.Busy)

	done := make(chan int, 1)
	go func() {
		resp := h.do("POST", "/api/instances/4/launch", `{"app":"com.example.app"}`)
		resp.Body.Close()
		done <- resp.StatusCode
	}()
	for waiting := true; waiting; time.Sleep(time.Millisecond) {
		h.f.mu.Lock()
		waiting = len(h.f.launches) == 0
		h.f.mu.Unlock()
	}
	var stop jobView
	expect(t, h.do("POST", "/api/instances/4/stop", nil), http.StatusAccepted, &stop)
	h.waitJob(stop.ID, stateIs(stateDone))
	close(gate)
	h.waitJob(j.ID, stateIs(stateDone))
	if code := <-done; code != http.StatusUnprocessableEntity { // it is off by now
		t.Fatal(code)
	}
}
