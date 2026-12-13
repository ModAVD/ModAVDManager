//go:build windows

package emu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// logRecorder keeps every log level, unlike logx.Collector (warnings and
// errors only): the skipped disk steps are information.
type logRecorder struct {
	mu   sync.Mutex
	msgs []string
}

func (r *logRecorder) sink(_ logx.Level, msg string) {
	r.mu.Lock()
	r.msgs = append(r.msgs, msg)
	r.mu.Unlock()
}

func (r *logRecorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.msgs, "\n")
}

// markInstanceEngine writes instances.<i>.engine like B2's create does for a
// new instance. The files stay classic: the gate must fire before any of them
// is read.
func markInstanceEngine(t *testing.T, m *Manager, i int, k engine.Kind) {
	t.Helper()
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(root.InstanceEngineKey, jsonord.NewString(string(k)))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestDiskCommandsRefusedForNextEngine: trim, info and compact refuse a new
// engine instance before the process scan, a lock or the overlay file is
// touched (ENGINE-DESIGN §7.10).
func TestDiskCommandsRefusedForNextEngine(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	ctx := context.Background()
	i := createFiles(t, m, nil)
	markInstanceEngine(t, m, i, engine.Next)
	overlay := filepath.Join(avd.Dir(m.Root, i), userdataOverlay)
	if err := os.WriteFile(overlay, []byte("classic data disk placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(overlay)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name string
		call func() error
	}{
		{"trim", func() error { _, err := m.DiskTrim(ctx, i); return err }},
		{"info", func() error { _, err := m.DiskInfo(ctx, i); return err }},
		{"compact", func() error { _, err := m.DiskCompact(ctx, i); return err }},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := qemuScanRecorder(t)
			err := c.call()
			if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "新引擎第一版不支持") {
				t.Fatalf("err = %v, want an unsupported new-engine error", err)
			}
			if strings.Contains(err.Error(), "没有在运行") {
				t.Fatalf("refused after the process check: %v", err)
			}
			if len(*asked) != 0 {
				t.Fatalf("process scan ran for indexes %v", *asked)
			}
			after, err := os.Stat(overlay)
			if err != nil {
				t.Fatal(err)
			}
			if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
				t.Fatalf("overlay changed: %d/%v -> %d/%v", before.Size(), before.ModTime(), after.Size(), after.ModTime())
			}
		})
	}
}

// TestUpdateDataDiskRefusedForNextEngine: set --data-gb and the disk mode go
// through Update; both are refused for a new instance and nothing is written.
func TestUpdateDataDiskRefusedForNextEngine(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	ctx := context.Background()
	n := 64
	i := createFiles(t, m, &n)
	markInstanceEngine(t, m, i, engine.Next)
	cfgPath := avd.ConfigPath(m.Root, i)
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	bigger := 96
	for _, req := range []UpdateRequest{{DataPartitionGB: &bigger}, {DataDiskAuto: true}} {
		if _, err := m.Update(ctx, i, req); errs.CodeOf(err) != errs.Unsupported ||
			!strings.Contains(err.Error(), "新引擎第一版不支持") {
			t.Fatalf("%+v: err = %v", req, err)
		}
	}
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) || configuredGB(t, m, i) != 64 {
		t.Fatalf("config changed: %d GB, %q -> %q", configuredGB(t, m, i), before, after)
	}
}

// TestBackgroundDiskStepsSkippedForNextEngine: every automatic disk step logs
// one skip line and writes nothing for a new instance.
func TestBackgroundDiskStepsSkippedForNextEngine(t *testing.T) {
	m, _ := opsTestManager(t)
	rec := &logRecorder{}
	m.Log = logx.New(rec.sink)
	ctx := context.Background()
	n := 64
	i := createFiles(t, m, &n)
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(avd.DataDiskModeKey, jsonord.NewString(avd.DataDiskAuto))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	markInstanceEngine(t, m, i, engine.Next)
	said := rec.text

	m.applyAutoDisk(i)
	if got := configuredGB(t, m, i); got != 64 || !strings.Contains(said(), "新引擎第一版不支持数据盘自动扩盘") {
		t.Fatalf("auto grow: %d GB, log %q", got, said())
	}

	m.checkDataSpace(ctx, i)
	if m.Root.InstanceMeta(i).Has(dataSpaceKey) || !strings.Contains(said(), "新引擎第一版不支持数据盘扩容") {
		t.Fatalf("data space: meta %v, log %q", m.Root.InstanceMeta(i).Has(dataSpaceKey), said())
	}

	m.autoTrim(ctx, i, setupLaunched)
	if m.Root.InstanceMeta(i).Has(diskTrimAtKey) || !strings.Contains(said(), "新引擎第一版不支持开机后自动回收磁盘空间") {
		t.Fatalf("auto trim: meta %v, log %q", m.Root.InstanceMeta(i).Has(diskTrimAtKey), said())
	}

	m.setupDownloadDisk(ctx, i, instsettings.Defaults())
	if !strings.Contains(said(), "新引擎第一版不支持下载盘") {
		t.Fatalf("download disk: log %q", said())
	}

	in, err := avd.Get(m.Root, i)
	if err != nil {
		t.Fatal(err)
	}
	m.setupLaunchPrefetch(ctx, in, instsettings.Defaults(), "")
	cancel := m.startDataPrefetch(ctx, in, instsettings.Defaults())
	cancel()
	if s := said(); !strings.Contains(s, "新引擎第一版不支持启动预读") || !strings.Contains(s, "新引擎第一版不支持数据盘预读") {
		t.Fatalf("prefetch: log %q", s)
	}
}

// TestHostDataBytesUsesEngineDiskFiles: the status reads only the engine's own
// data disk names; a new instance has none named yet, so nothing classic is
// opened for it.
func TestHostDataBytesUsesEngineDiskFiles(t *testing.T) {
	m := diskTestManager(t, 500<<30)
	i := createFiles(t, m, nil)
	in, err := avd.Get(m.Root, i)
	if err != nil {
		t.Fatal(err)
	}
	if got := hostDataBytes(in.Dir, in.Engine); got != 3<<30 {
		t.Fatalf("classic host bytes = %d, want 3 GB", got)
	}
	markInstanceEngine(t, m, i, engine.Next)
	if in, err = avd.Get(m.Root, i); err != nil {
		t.Fatal(err)
	}
	if got := hostDataBytes(in.Dir, in.Engine); got != -1 {
		t.Fatalf("next host bytes = %d, want -1: classic disk names must not be read", got)
	}
}
