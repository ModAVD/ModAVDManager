//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"os"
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
	"modavd/internal/win"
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
// new instance. Tests supply the files for the paths they exercise.
func markInstanceEngine(t *testing.T, m *Manager, i int, k engine.Kind) {
	t.Helper()
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(root.InstanceEngineKey, jsonord.NewString(string(k)))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// An unknown engine still cannot reach the process scan or disk tools.
func TestDiskCommandsRefusedForUnknownEngine(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	markInstanceEngine(t, m, 3, engine.Kind("bogus"))
	asked := qemuScanRecorder(t)
	if _, err := m.DiskTrim(t.Context(), 3); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("trim: %v", err)
	}
	if _, err := m.DiskCompact(t.Context(), 3); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("compact: %v", err)
	}
	if len(*asked) != 0 {
		t.Fatalf("unexpected process scan: %v", *asked)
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

// TestBackgroundDiskStepsSkippedForNextEngine: the other automatic disk steps log
// one skip line each and write nothing for a new instance.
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
// data disk names. A new instance with only classic files has no usage to report.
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

func TestDiskTrimEngines(t *testing.T) {
	for _, name := range []string{"classic", "next", "offline", "booting", "noDiscard", "failedProbe", "failedTrim"} {
		t.Run(name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			i := createFiles(t, m, nil)
			probe := "su 0 sh -c 'cat /sys/block/vdc/queue/discard_max_bytes'"
			if name != "classic" {
				markInstanceEngine(t, m, i, engine.Next)
				probe = "su 0 sh -c '" + nextDiscardProbe + "'"
			}
			if name != "offline" {
				qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: {PID: 4242}} }
			}
			rec := &logRecorder{}
			m.Log = logx.New(rec.sink)
			var probes, trims int
			m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
				switch args[len(args)-1] {
				case "sys.boot_completed":
					if name != "booting" {
						fmt.Fprintln(out, 1)
					}
				case probe:
					probes++
					if name == "noDiscard" {
						fmt.Fprintln(out, 0)
						return 0
					}
					fmt.Fprintln(out, 4096)
					if name == "failedProbe" {
						return 1
					}
				case "su 0 sh -c 'sm idle-maint run'":
					trims++
					if name == "failedTrim" {
						return 1
					}
				default:
					t.Errorf("unexpected adb command: %q", args)
					return 1
				}
				return 0
			}
			res, err := m.DiskTrim(t.Context(), i)
			switch name {
			case "offline", "booting":
				if errs.CodeOf(err) != errs.Unsupported || probes != 0 || trims != 0 {
					t.Fatalf("early trim: %v %d %d", err, probes, trims)
				}
			case "noDiscard", "failedProbe":
				if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "/data") || probes != 1 || trims != 0 {
					t.Fatalf("discard gate: %v %d %d", err, probes, trims)
				}
				m.autoTrim(t.Context(), i, setupLaunched)
				if !strings.Contains(rec.text(), "/data") || probes != 2 || trims != 0 || r.InstanceMeta(i).Has(diskTrimAtKey) {
					t.Fatal("auto trim ignored missing discard")
				}
			case "failedTrim":
				if errs.CodeOf(err) != errs.Internal || res != nil || trims != 1 {
					t.Fatalf("trim error: %+v %v", res, err)
				}
			default:
				if err != nil || res == nil || *res != (DiskTrimResult{Index: i, DiscardMaxBytes: 4096}) || probes != 1 || trims != 1 || r.InstanceMeta(i).Has(diskTrimAtKey) {
					t.Fatalf("trim: %+v %v probes=%d trims=%d", res, err, probes, trims)
				}
			}
		})
	}
}
