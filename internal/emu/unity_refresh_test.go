package emu

import (
	"crypto/sha256"
	"fmt"
	"modavd/internal/jsonord"
	"os"
	"path/filepath"
	"testing"
)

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
