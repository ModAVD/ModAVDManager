//go:build windows

package emu

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/windowfps"
)

func TestNextWindowFPSUpdate(t *testing.T) {
	m, _ := opsTestManager(t)
	inst := nextBootInstance(t, m, CreateRequest{})
	for _, on := range []bool{true, false} {
		res, err := m.Update(t.Context(), inst.Index, UpdateRequest{ShowWindowFPS: &on})
		if err != nil || res.Applied["show_window_fps"] != on || res.Instance.Config.ShowWindowFPS != on || res.AppliesNextBoot {
			t.Fatalf("update %t = %+v, %v", on, res, err)
		}
		if got := windowfps.Enabled(m.Root.InstanceMeta(inst.Index)); got != on {
			t.Fatalf("saved preference = %t, want %t", got, on)
		}
	}

	i := 4
	spec, ok := engine.For(engine.Classic)
	if !ok {
		t.Fatal("Classic fixture spec missing")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(t.Context(), CreateRequest{Engine: engine.Classic, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := m.Update(t.Context(), i, UpdateRequest{ShowWindowFPS: &on}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("Classic accepted the FPS overlay: %v", err)
	}
	if windowfps.Enabled(m.Root.InstanceMeta(i)) {
		t.Fatal("refused update still saved the preference")
	}
}
