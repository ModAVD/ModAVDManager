//go:build windows

package ui

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/pagestate"
	"modavd/internal/testutil"
)

func TestPageStateEndpoints(t *testing.T) {
	local := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", local) // page-state.json lives under the user's directory: a fresh one
	t.Setenv("XDG_CONFIG_HOME", local)
	h := newHarness(t, nil)
	body := func(resp *http.Response) string {
		t.Helper()
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status %d, %v: %s", resp.StatusCode, err, b)
		}
		return strings.TrimSpace(string(b))
	}

	// nothing saved: the defaults, with no null in them
	const fresh = `{"layout":{"mode":"auto","base":285,"sizes":{},"order":[]},"seen":[],"apps":{},"preview_fps":15}`
	if got := body(h.do("GET", "/api/page-state", nil)); got != fresh {
		t.Fatalf("fresh: %s", got)
	}

	const layout = `"layout":{"mode":"free","base":300,"sizes":{"0":"L","3":"S"},"order":[2,0,1]}`
	if got := body(h.do("PUT", "/api/page-state", `{`+layout+`}`)); got != `{`+layout+`,"seen":[],"apps":{},"preview_fps":15}` {
		t.Fatalf("PUT layout: %s", got)
	}
	const both = `{` + layout + `,"seen":["3:create:x","drive"],"apps":{},"preview_fps":15}`
	if got := body(h.do("PUT", "/api/page-state", `{"see":["3:create:x","drive"],"unsee":["job:j1"]}`)); got != both {
		t.Fatalf("PUT see: %s", got)
	}
	if got := body(h.do("GET", "/api/page-state", nil)); got != both {
		t.Fatalf("GET after PUT: %s", got)
	}
	const three = `{` + layout + `,"seen":["3:create:x","drive"],"apps":{"3":["com.x","com.y"],"4":[]},"preview_fps":15}`
	if got := body(h.do("PUT", "/api/page-state", `{"apps":{"3":["com.x","com.y"],"4":[]}}`)); got != three {
		t.Fatalf("PUT apps: %s", got)
	}
	file := filepath.Join(local, "ModAVD", "page-state.json")
	written, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	expectError(t, h.do("PUT", "/api/page-state", `{}`), 400, errs.Usage)
	expectError(t, h.do("PUT", "/api/page-state", nil), 400, errs.Usage)
	expectError(t, h.do("PUT", "/api/page-state", `{"sizes":{}}`), 400, errs.Usage)
	expectError(t, h.do("PUT", "/api/page-state", `{"layout":{"mode":"free","base":300,"width":1}}`), 400, errs.Usage)
	expectError(t, h.do("PUT", "/api/page-state", `{"layout":{"mode":"free","base":"300"}}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/page-state", `{"layout":{"mode":"free"}}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/page-state", `{"layout":{"mode":"free","base":300,"order":[1,1]}}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/page-state", `{"seen":["drive"]}`), 400, errs.Usage)
	expectError(t, h.do("PUT", "/api/page-state", `{"see":[""]}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/page-state", `{"unsee":[""]}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/page-state", `{"see":["`+strings.Repeat("a", maxJSONBody)+`"]}`), 400, errs.Usage)
	expectError(t, h.do("PUT", "/api/page-state", `{"apps":{"3":["x"]}}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/page-state", `{"apps":{"3":"com.x"}}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/page-state", `{"see":["x"],"apps":{"5":[]}}`), 400, errs.InvalidArgument)
	if now, err := os.ReadFile(file); err != nil || string(now) != string(written) {
		t.Fatalf("a refused PUT changed the file: %v\n%s", err, now)
	}
}

// A new instance gets the number of a deleted one: it must not come with its card size, its place and its apps.
func TestDeleteForgetsTheCard(t *testing.T) {
	local := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("XDG_CONFIG_HOME", local)
	h := newHarness(t, nil)
	var job jobView
	expect(t, h.do("POST", "/api/instances", `{"index":2}`), http.StatusAccepted, &job)
	h.waitJob(job.ID, stateIs(stateDone))
	expect(t, h.do("PUT", "/api/page-state",
		`{"layout":{"mode":"free","base":300,"sizes":{"1":"M","2":"X"},"order":[2,1]},"see":["2:room","drive"],"apps":{"1":["com.x"],"2":["com.y"]}}`), 200, nil)

	// a delete that did not happen keeps it
	expectError(t, h.do("DELETE", "/api/instances/2", nil), 400, errs.Usage)
	expectError(t, h.do("DELETE", "/api/instances/9?confirm=1", nil), 404, errs.NotFound)
	var got pagestate.State
	expect(t, h.do("GET", "/api/page-state", nil), 200, &got)
	if len(got.Layout.Sizes) != 2 || len(got.Layout.Order) != 2 || len(got.Apps) != 2 {
		t.Fatalf("before the delete: %+v", got)
	}

	expect(t, h.do("DELETE", "/api/instances/2?confirm=1", nil), http.StatusOK, nil)
	got = pagestate.State{} // decoding into the old one would keep the entries of its map
	expect(t, h.do("GET", "/api/page-state", nil), 200, &got)
	want := pagestate.State{Layout: pagestate.Layout{Mode: "free", Base: 300, Sizes: map[string]string{"1": "M"}, Order: []int{1}},
		Seen: []string{"drive"}, Apps: map[string][]string{"1": {"com.x"}}, PreviewFPS: pagestate.DefaultPreviewFPS}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after the delete: %+v", got)
	}

	// what cannot be forgotten does not fail the delete
	file := filepath.Join(local, "ModAVD", "page-state.json")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o755); err != nil {
		t.Fatal(err)
	}
	expectError(t, h.do("GET", "/api/page-state", nil), 500, errs.Internal)
	expect(t, h.do("POST", "/api/instances", `{"index":3}`), http.StatusAccepted, &job)
	h.waitJob(job.ID, stateIs(stateDone))
	expect(t, h.do("DELETE", "/api/instances/3?confirm=1", nil), http.StatusOK, nil)
}

func TestPreviewFPSPageState(t *testing.T) {
	local := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("XDG_CONFIG_HOME", local)
	first, second := newHarness(t, nil), newHarness(t, nil)
	read := func(h *harness) map[string]any {
		var got map[string]any
		expect(t, h.do("GET", "/api/page-state", nil), 200, &got)
		return got
	}
	if got := read(first)["preview_fps"]; got != float64(15) {
		t.Errorf("default preview FPS: %v", got)
	}
	const existing = `{"layout":{"mode":"free","base":300,"sizes":{"3":"L"},"order":[3]},"see":["drive"],"apps":{"3":["com.x"]}}`
	expect(t, first.do("PUT", "/api/page-state", existing), 200, nil)
	before := read(first)
	expect(t, first.do("PUT", "/api/page-state", `{"preview_fps":60}`), 200, nil)
	want := before
	want["preview_fps"] = float64(60)
	if got := read(first); !reflect.DeepEqual(got, want) {
		t.Fatalf("preview save replaced other state: %#v", got)
	}
	if got := read(second)["preview_fps"]; got != float64(15) {
		t.Fatalf("other root sees first preference: %v", got)
	}
	expect(t, second.do("PUT", "/api/page-state", `{"preview_fps":30}`), 200, nil)
	expect(t, first.do("PUT", "/api/page-state", `{"see":["another"]}`), 200, nil)
	if got := read(first)["preview_fps"]; got != float64(60) {
		t.Fatalf("unrelated save lost preference: %v", got)
	}
	if got := read(second)["preview_fps"]; got != float64(30) {
		t.Fatalf("different root lost own preference: %v", got)
	}
	file := filepath.Join(local, "ModAVD", "page-state.json")
	written, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"preview_fps":0,"see":["bad"]}`, `{"preview_fps":24}`, `{"preview_fps":120}`, `{"preview_fps":"60"}`} {
		expectError(t, first.do("PUT", "/api/page-state", bad), 400, errs.InvalidArgument)
	}
	if now, err := os.ReadFile(file); err != nil || string(now) != string(written) {
		t.Fatalf("invalid preview preference wrote state: %v", err)
	}
	expect(t, first.do("PUT", "/api/page-state", `{"preview_fps":15}`), 200, nil)
	if got := read(first)["preview_fps"]; got != float64(15) {
		t.Fatalf("explicit default was not restored: %v", got)
	}
}
