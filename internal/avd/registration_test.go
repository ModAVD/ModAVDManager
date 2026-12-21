package avd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/root"
)

func TestRepairMovedRegistration(t *testing.T) {
	oldDir := filepath.Join(t.TempDir(), "old root")
	if err := os.Mkdir(oldDir, 0755); err != nil {
		t.Fatal(err)
	}
	old, err := root.New(oldDir)
	if err != nil {
		t.Fatal(err)
	}
	const i = 1
	if _, err := Create(old, i, CreateOptions{MemoryMB: 4096, CPU: 4, DataPartitionGB: 64, FPS: 60}); err != nil {
		t.Fatal(err)
	}
	reg, err := ReadIni(IniPath(old, i))
	if err != nil {
		t.Fatal(err)
	}
	reg.Set("extra", "keep=me")
	if err := WriteIni(IniPath(old, i), reg); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(ConfigPath(old, i))
	if err != nil {
		t.Fatal(err)
	}
	const disk = "userdata.img"
	if err := os.WriteFile(filepath.Join(Dir(old, i), disk), []byte("instance data"), 0644); err != nil {
		t.Fatal(err)
	}

	newDir := filepath.Join(filepath.Dir(old.Dir), "new root")
	if err := os.Rename(old.Dir, newDir); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(newDir)
	if err != nil {
		t.Fatal(err)
	}
	p := IniPath(r, i)
	original, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}

	// An occupied temp path makes the normal atomic write fail without touching the registration.
	tmp := fmt.Sprintf("%s.modavd-%d.tmp", p, os.Getpid())
	if err := os.Mkdir(tmp, 0755); err != nil {
		t.Fatal(err)
	}
	if changed, err := RepairMovedRegistration(r, i); err == nil || changed {
		t.Fatalf("blocked write: changed=%v, err=%v", changed, err)
	}
	if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("failed repair changed the registration: %q, %v", got, err)
	}

	if changed, err := RepairMovedRegistration(r, i); err != nil || !changed {
		t.Fatalf("moved root: changed=%v, err=%v", changed, err)
	}
	got, err := ReadIni(p)
	if err != nil || got.Value("path") != Dir(r, i) || got.Value("path.rel") != filepath.Join(root.AvdDir, "mas_1.avd") ||
		got.Value("target") != reg.Value("target") || got.Value("extra") != "keep=me" {
		t.Fatalf("repaired registration: %+v, %v", got, err)
	}
	if got, err := os.ReadFile(ConfigPath(r, i)); err != nil || !bytes.Equal(got, config) {
		t.Fatalf("repair changed config: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(Dir(r, i), disk)); err != nil || string(got) != "instance data" {
		t.Fatalf("repair changed user data: %q, %v", got, err)
	}
	if err := os.Mkdir(tmp, 0755); err != nil {
		t.Fatal(err)
	}
	if changed, err := RepairMovedRegistration(r, i); err != nil || changed {
		t.Fatalf("already correct: changed=%v, err=%v", changed, err)
	}
}

func TestRepairMovedRegistrationLeavesOtherPathsAlone(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const i = 1
	if _, err := Create(r, i, CreateOptions{MemoryMB: 4096, CPU: 4, DataPartitionGB: 64, FPS: 60}); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), root.AvdDir, "mas_1.avd")
	if err := os.MkdirAll(other, 0755); err != nil {
		t.Fatal(err)
	}
	p := IniPath(r, i)
	for _, name := range []string{other, filepath.Join(r.Dir, "custom", "mas_1.avd"), filepath.Join(r.AvdHome(), "mas_2.avd")} {
		t.Run(filepath.Base(filepath.Dir(filepath.Dir(name)))+"_"+filepath.Base(name), func(t *testing.T) {
			ini := NewIni()
			ini.Set("path", name)
			ini.Set("path.rel", filepath.Join(root.AvdDir, "mas_1.avd"))
			if err := WriteIni(p, ini); err != nil {
				t.Fatal(err)
			}
			if changed, err := RepairMovedRegistration(r, i); err == nil || changed {
				t.Fatalf("non-relocation %q: changed=%v, err=%v", name, changed, err)
			}
			got, err := ReadIni(p)
			if err != nil || got.Value("path") != name {
				t.Fatalf("registration changed: %+v, %v", got, err)
			}
		})
	}
}
