package emu

import (
	"context"
	"crypto/sha256"
	"fmt"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUnityLaunchWithoutRootIsNoop(t *testing.T) {
	(&Manager{}).scheduleUnityRefresh(t.Context(), 3, "org.example.game")
}
func TestUnityProfileCandidate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, unityProfilesFile)
	if unityProfileCandidate(dir, "org.example.game") {
		t.Fatal("missing profile accepted")
	}
	if err := os.WriteFile(path, []byte("[{\"fingerprint\":{\"package\":\"org.example.game\"}}]"), 0600); err != nil {
		t.Fatal(err)
	}
	if !unityProfileCandidate(dir, "org.example.game") || unityProfileCandidate(dir, "org.example.other") || unityProfileCandidate(dir, "org.example.game.fake") {
		t.Fatal("package candidate filter wrong")
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if unityProfileCandidate(dir, "org.example.game") {
		t.Fatal("invalid profile accepted")
	}
}
func TestUnityScheduleCanceledNoop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	(&Manager{}).scheduleUnityRefresh(ctx, 3, "org.example.game")
}
func TestUnityEngineSourcePin(t *testing.T) {
	file := filepath.Join(t.TempDir(), "source")
	data := []byte("reviewed engine fixture")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	pin := fmt.Sprintf("%x", sha256.Sum256(data))
	if got, e := unitySourceBytes(file, pin); e != nil || string(got) != string(data) {
		t.Fatal(got, e)
	}
	if _, e := unitySourceBytes(file, "incorrect"); e == nil {
		t.Fatal("modified engine source accepted")
	}
}
func TestUnityEngineEnvelope(t *testing.T) {
	in := UnityRefreshInfo{Index: 8, Available: true, Enabled: true, Target: 240}
	result, err := decodeUnityResult(in, []byte("{\"ok\":true,\"message\":\"completed\",\"index\":8,\"state\":\"observed\",\"observed\":3,\"modified\":2,\"cleaned\":true}"), false)
	if err != nil || !result.Available || result.State != "observed" || result.Modified == nil || *result.Modified != 2 {
		t.Fatal(result, err)
	}
	if _, err := decodeUnityResult(in, []byte("{\"ok\":true,\"index\":8,\"state\":\"observed\",\"cleaned\":true}"), true); err != nil {
		t.Fatal("status profile", err)
	}
	for _, bad := range []string{"{}", "not json", "{\"ok\":true,\"state\":\"observed\",\"index\":7}", "{\"ok\":true,\"index\":8}", "{\"ok\":true,\"index\":8,\"state\":\"observed\",\"modified\":true,\"cleaned\":true}", "{\"ok\":true,\"index\":8,\"state\":\"observed\",\"observed\":1,\"modified\":2,\"cleaned\":true}", "{\"ok\":true,\"index\":8,\"state\":\"observed\",\"observed\":1,\"modified\":1,\"cleaned\":false}", "{\"ok\":true,\"index\":8,\"state\":\"invented\"}"} {
		if _, err := decodeUnityResult(in, []byte(bad), false); err == nil {
			t.Fatal("invalid envelope accepted", bad)
		}
	}
}
func TestUnityRefreshEffectiveTarget(t *testing.T) {
	for _, tc := range []struct {
		requested, target int
		valid             bool
	}{{300, 300, true}, {500, 500, true}, {500, 300, true}, {300, 501, false}, {500, 0, false}, {300, 500, false}} {
		in := UnityRefreshInfo{Index: 8, Target: tc.requested}
		body := fmt.Sprintf(`{"ok":true,"index":8,"state":"observed","cleaned":true,"observed":1,"modified":1,"requested_target":%d,"target":%d}`, tc.requested, tc.target)
		got, err := decodeUnityResult(in, []byte(body), false)
		if tc.valid && (err != nil || got.Target != tc.target || got.RequestedTarget == nil || *got.RequestedTarget != tc.requested) || !tc.valid && err == nil {
			t.Fatalf("%+v: %+v %v", tc, got, err)
		}
	}
}
func TestUnityRefreshDefaultPreference(t *testing.T) {
	m := jsonord.NewObject().Obj()
	if !unityEnabled(m) {
		t.Fatal("default preference disabled")
	}
	m.Set(unityRefreshSetting, jsonord.NewBool(false))
	if unityEnabled(m) {
		t.Fatal("explicit off ignored")
	}
	m.Set(unityRefreshSetting, jsonord.NewBool(true))
	if !unityEnabled(m) {
		t.Fatal("explicit on ignored")
	}
	m.Set(unityRefreshSetting, jsonord.NewString("invalid"))
	if unityEnabled(m) {
		t.Fatal("invalid preference enabled")
	}
}

func TestUnitySessionLockDoesNotBlockAppLaunch(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0755); err != nil {
		t.Fatal(err)
	}
	m := New(r, nil)
	l, err := m.lockUnityRefresh(3)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock()
	if m.lockHeld(3, "bridge") || m.lockHeld(3, bridgeTaskLock) {
		t.Fatal("compatibility session holds app-launch lock")
	}
	if second, e := m.lockUnityRefresh(3); errs.CodeOf(e) != errs.Busy {
		if second != nil {
			second.Unlock()
		}
		t.Fatalf("second session: %v", e)
	}
	if unlock, e := m.lockInstanceForCompact(3); errs.CodeOf(e) != errs.Busy {
		if unlock != nil {
			unlock()
		}
		t.Fatalf("compact while session: %v", e)
	}
}

func TestUnityRuntimeSharedLease(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, b := New(r, nil), New(r, nil)
	first, err := a.lockUnityRuntime(false)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Unlock()
	second, err := b.lockUnityRuntime(false)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Unlock()
	if l, err := b.lockUnityRuntime(true); errs.CodeOf(err) != errs.Busy {
		if l != nil {
			l.Unlock()
		}
		t.Fatalf("repair with readers: %v", err)
	}
	first.Unlock()
	second.Unlock()
	repair, err := b.lockUnityRuntime(true)
	if err != nil {
		t.Fatal(err)
	}
	defer repair.Unlock()
	if l, err := a.lockUnityRuntime(false); errs.CodeOf(err) != errs.Busy {
		if l != nil {
			l.Unlock()
		}
		t.Fatalf("session during repair: %v", err)
	}
}

func TestUnitySessionLifecycleCancellation(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, nil)
	for _, kind := range []string{"start", "bridge", bridgeTaskLock} {
		blocker, ok, err := m.tryOperationLock(3, kind)
		if !ok || err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		lock, err := m.lockUnityRefresh(3)
		if err != nil {
			blocker.Unlock()
			t.Fatal(err)
		}
		_, end, err := m.unitySessionContext(t.Context(), 3)
		end()
		lock.Unlock()
		blocker.Unlock()
		if errs.CodeOf(err) != errs.Busy {
			t.Fatalf("session during %s: %v", kind, err)
		}
	}
	lock, err := m.lockUnityRefresh(3)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	ctx, end, err := m.unitySessionContext(t.Context(), 3)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if bridge, ok, err := m.tryOperationLock(3, "bridge"); ok || errs.CodeOf(err) != errs.Busy {
		if bridge != nil {
			bridge.Unlock()
		}
		t.Fatalf("bridge during session: %v", err)
	}
	stop, ok, err := m.tryOperationLock(3, "stop")
	if !ok || err != nil {
		t.Fatalf("stop: %v", err)
	}
	defer stop.Unlock()
	done := make(chan struct{})
	go func() { <-ctx.Done(); end(); lock.Unlock(); close(done) }()
	if !m.requestUnityStop(t.Context(), 3, 2*time.Second) {
		t.Fatal("session did not release on stop")
	}
	<-done
	if ctx.Err() == nil {
		t.Fatal("session not canceled")
	}
}
