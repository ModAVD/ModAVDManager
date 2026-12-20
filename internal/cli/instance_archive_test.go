// SPDX-License-Identifier: AGPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

type archiveCLIProbe struct {
	manager
	path, title string
	index       int
	err         error
	calls       int
}

func (f *archiveCLIProbe) ExportInstance(_ context.Context, i int, path string, progress func(emu.Progress)) (*emu.InstanceArchiveResult, error) {
	f.index, f.path = i, path
	f.calls++
	progress(emu.Progress{Step: "copy", Done: 400, Total: 1000, Message: "copying"})
	return &emu.InstanceArchiveResult{Path: path, Instance: emu.InstanceInfo{Index: i}}, f.err
}

func (f *archiveCLIProbe) ImportInstance(_ context.Context, path, title string, progress func(emu.Progress)) (*emu.InstanceArchiveResult, error) {
	f.title, f.path = title, path
	f.calls++
	progress(emu.Progress{Step: "read", Message: "reading"})
	return &emu.InstanceArchiveResult{Path: path, Instance: emu.InstanceInfo{Index: 7}}, f.err
}

func (*archiveCLIProbe) Wait(time.Duration) {}

func TestCLIInstanceArchive(t *testing.T) {
	m := &archiveCLIProbe{}
	d := deps{newManager: func(string, *logx.Logger) (manager, error) { return m, nil }}
	file := filepath.Join(t.TempDir(), "实例备份 with space.modavd")
	var out, log bytes.Buffer
	invoke := func(args ...string) int {
		out.Reset()
		log.Reset()
		return run(t.Context(), args, strings.NewReader(""), &out, &log, d)
	}
	if rc := invoke("export", "mas_2", file, "--json"); rc != 0 || m.index != 2 || m.path != file || !strings.Contains(log.String(), "40% copying") {
		t.Fatalf("export: code %d, path %q, index %d, stderr %q", rc, m.path, m.index, log.String())
	}
	var res struct {
		OK   bool                      `json:"ok"`
		Data emu.InstanceArchiveResult `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || !res.OK || res.Data.Path != file || res.Data.Instance.Index != 2 {
		t.Fatalf("export JSON: %v, %q", err, out.String())
	}
	if rc := invoke("import", file, "--title", "外服"); rc != 0 || m.title != "外服" || m.path != file || !strings.Contains(out.String(), "已导入为") || !strings.Contains(log.String(), "reading") {
		t.Fatalf("import: code %d, path %q, title %q, stdout %q, stderr %q", rc, m.path, m.title, out.String(), log.String())
	}
	if rc := invoke("import", file, "--index", "2"); rc == 0 || m.calls != 2 {
		t.Fatalf("import accepted a destination index: %d, calls %d", rc, m.calls)
	}
	m.err = errs.New(errs.Busy, "fixture still running")
	if rc := invoke("export", "1", file, "--json"); rc != errs.ExitCode(m.err) || !strings.Contains(out.String(), errs.Busy) {
		t.Fatalf("error: code %d, stdout %q", rc, out.String())
	}
}
