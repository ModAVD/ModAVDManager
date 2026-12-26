//go:build linux

package disk_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/boot"
	"modavd/internal/emu/disk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func TestLinuxNextKeyDiskCaseOnlyMove(t *testing.T) {
	parent := t.TempDir()
	oldDir, newDir := filepath.Join(parent, "ModAVD"), filepath.Join(parent, "modavd")
	if err := os.Mkdir(oldDir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(newDir); err == nil {
		t.Skip("case-insensitive filesystem")
	}
	old, err := root.New(oldDir)
	if err != nil {
		t.Fatal(err)
	}
	const i = 1
	in, err := avd.Create(old, i, avd.CreateOptions{Engine: engine.Next, MemoryMB: 4096, CPU: 4, FPS: 60, DataPartitionGB: 64})
	if err != nil {
		t.Fatal(err)
	}
	if err := old.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(in.Engine)
	if !ok {
		t.Fatal("missing Next engine spec")
	}
	write := func(path, value string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const name = "encryptionkey.img"
	previous := filepath.Join(old.SDK(), spec.ImageSysdir, name)
	write(previous, "raw key")
	write(filepath.Join(in.Dir, name+".qcow2"), previous)
	write(filepath.Join(in.Dir, spec.DataDiskBacking()), "raw data")
	write(filepath.Join(in.Dir, spec.DataDiskOverlay()), "user data")
	if err := os.Rename(oldDir, newDir); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(newDir)
	if err != nil {
		t.Fatal(err)
	}
	in, err = avd.Get(r, i)
	if err != nil {
		t.Fatal(err)
	}
	registration := avd.IniPath(r, i)
	reg, err := avd.ReadIni(registration)
	if err != nil || avd.MovedRoot(r, i, reg) != old.Dir {
		t.Fatalf("expected a moved registration: %v", err)
	}
	base := filepath.Join(r.SDK(), spec.ImageSysdir, name)
	overlay := filepath.Join(in.Dir, name+".qcow2")
	files := []string{registration, avd.ConfigPath(r, i), base, overlay,
		filepath.Join(in.Dir, spec.DataDiskBacking()), filepath.Join(in.Dir, spec.DataDiskOverlay())}
	before := make(map[string]string)
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		before[p] = string(b)
	}
	backing := previous
	key := disk.KeyOverlay{Path: overlay, Base: base}
	key.Run = func(_ context.Context, _ time.Duration, args ...string) ([]byte, []byte, int, error) {
		if !slices.Equal(args, []string{"info", "--output=json", overlay}) {
			t.Fatalf("unexpected disk operation: %v", args)
		}
		b, err := json.Marshal(disk.QemuImgInfoResult{
			Format: "qcow2", VirtualSize: 7, BackingFilename: backing, BackingFilenameFmt: "raw",
		})
		return b, nil, 0, err
	}
	s := &disk.Service{Root: r, Initialized: func(i int) bool { return boot.Initialized(r, i) }}
	check := func() error { return s.PrepareKeyOverlay(t.Context(), in, spec, key, false) }
	if err := check(); errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(errs.OutputOf(err), previous) {
		t.Fatalf("missing original backing path must stop launch and name the missing file: %v", err)
	}
	// Equal bytes in another installation do not prove file identity.
	write(previous, "raw key")
	if err := check(); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("accepted a separate copy of the backing file: %v", err)
	}
	if err := os.Remove(previous); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(base, previous); err != nil {
		t.Fatal(err)
	}
	if err := check(); err != nil {
		t.Fatalf("rejected a verified alias for the same file: %v", err)
	}
	backing, err = filepath.Rel(in.Dir, filepath.Join(filepath.Dir(base), "EncryptionKey.img"))
	if err != nil {
		t.Fatal(err)
	}
	if err := check(); errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(errs.OutputOf(err), "EncryptionKey.img") {
		t.Fatalf("accepted a relative backing with incorrect case: %v", err)
	}
	for p, want := range before {
		if b, err := os.ReadFile(p); err != nil || string(b) != want {
			t.Errorf("preflight changed %s: %v", p, err)
		}
	}
}
