//go:build windows

package ui

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/testutil"
)

func TestCreateMTPickerCancel(t *testing.T) {
	h := newHarness(t, nil)
	calls := 0
	h.s.folders.apk = func(string) (string, error) { calls++; return "", nil }
	var got struct {
		Canceled bool `json:"canceled"`
	}
	expect(t, h.do("POST", "/api/instances", `{"preinstall_mt":true}`), http.StatusOK, &got)
	if calls != 1 || !got.Canceled || len(h.f.created) != 0 {
		t.Fatalf("cancel: calls=%d response=%+v created=%v", calls, got, h.f.created)
	}
	expect(t, h.do("POST", "/api/instances", `{"preinstall_mt":true,"count":2}`), http.StatusOK, &got)
	if calls != 2 || len(h.f.created) != 0 {
		t.Fatalf("batch cancel: calls=%d creates=%d", calls, len(h.f.created))
	}
}

func TestCreateMTLocalAPK(t *testing.T) {
	h := newHarness(t, nil)
	mt := testutil.ManifestAPK(t, "本地管理器.APK", "bin.mt.plus")
	wrong := testutil.ManifestAPK(t, "MT管理器.apk", "example.not.mt")
	empty := filepath.Join(t.TempDir(), "empty.apk")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	path, calls := "", 0
	h.s.folders.apk = func(string) (string, error) { calls++; return path, nil }
	expectError(t, h.do("POST", "/api/instances", `{"preinstall_mt":true,"apk_path":"C:\\x.apk"}`), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/instances", `{"preinstall_mt":true,"count":10}`), http.StatusBadRequest, errs.InvalidArgument)
	if calls != 0 {
		t.Fatal("invalid request opened native picker")
	}
	for _, p := range []string{wrong, empty, filepath.Join(t.TempDir(), "missing.apk")} {
		path = p
		expectError(t, h.do("POST", "/api/instances", `{"preinstall_mt":true}`), http.StatusBadRequest, errs.InvalidArgument)
	}
	if len(h.f.created) != 0 {
		t.Fatal("invalid APK admitted a creation")
	}
	var off, on jobView
	expect(t, h.do("POST", "/api/instances", `{"preinstall_mt":false}`), http.StatusAccepted, &off)
	h.waitJob(off.ID, stateIs(stateDone))
	if calls != 3 {
		t.Fatal("default/off opened a picker")
	}
	path = mt
	expect(t, h.do("POST", "/api/instances", `{"preinstall_mt":true}`), http.StatusAccepted, &on)
	h.waitJob(on.ID, stateIs(stateDone))
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if calls != 4 || len(h.f.created) != 2 || h.f.created[0].PreinstallMTAPK != "" || h.f.created[1].PreinstallMTAPK != mt || *h.f.created[1].Index != on.Index {
		t.Fatalf("create routing: calls=%d requests=%+v", calls, h.f.created)
	}
}

func TestCreateMTBatchSelectsOnce(t *testing.T) {
	mt := testutil.ManifestAPK(t, "local.apk", "bin.mt.plus")
	received := make(chan emu.CreateRequest, 3)
	b := &batchTestBackend{create: func(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
		received <- req
		if *req.Index == 1 {
			return nil, errs.New(errs.Internal, "fixture preinstall failure")
		}
		return &emu.InstanceInfo{Index: *req.Index}, nil
	}}
	s := newBatchTestServer(t, b)
	calls := 0
	s.folders.apk = func(string) (string, error) { calls++; return mt, nil }
	var batch createBatchView
	batchJSON(t, s, "POST", "/api/instances", `{"count":3,"preinstall_mt":true}`, http.StatusAccepted, &batch)
	if len(batch.Jobs) != 3 || calls != 1 {
		t.Fatalf("batch jobs=%+v dialogs=%d", batch.Jobs, calls)
	}
	for k, want := range []string{stateDone, stateFailed, stateDone} {
		req := batchWait(t, received)
		if req.Index == nil || *req.Index != batch.Jobs[k].Index || req.PreinstallMTAPK != mt {
			t.Fatalf("request %d: %+v", k, req)
		}
		batchDone(t, s, batch.Jobs[k].ID, want)
	}
	if calls != 1 {
		t.Fatalf("opened %d dialogs", calls)
	}
}

func TestCreateMTResumeSelection(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOffline)
	err := h.s.root.EditInstanceMeta(3, func(meta *jsonord.Obj) error {
		meta.Set("creationState", jsonord.NewString("failed"))
		meta.Set(avd.CreationMTKey, jsonord.NewBool(true))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	mt := testutil.ManifestAPK(t, "local.apk", "bin.mt.plus")
	path, calls := "", 0
	h.s.folders.apk = func(string) (string, error) { calls++; return path, nil }
	const endpoint = "/api/instances/3/resume"
	var cancel struct {
		Canceled bool `json:"canceled"`
	}
	expect(t, h.do("POST", endpoint, "{}"), http.StatusOK, &cancel)
	if !cancel.Canceled || calls != 1 || len(h.f.created) != 0 {
		t.Fatal("resume cancel admitted job")
	}
	path = mt
	var job jobView
	expect(t, h.do("POST", endpoint, "{}"), http.StatusAccepted, &job)
	h.waitJob(job.ID, stateIs(stateDone))
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if calls != 2 || len(h.f.created) != 1 || !h.f.created[0].Resume || h.f.created[0].PreinstallMTAPK != mt || *h.f.created[0].Index != 3 {
		t.Fatalf("resume calls=%d requests=%+v", calls, h.f.created)
	}
}
