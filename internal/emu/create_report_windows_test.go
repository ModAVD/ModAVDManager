package emu_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"

	"modavd/internal/cli"
	"modavd/internal/emu"
	"modavd/internal/host"
	"modavd/internal/i18n"
	"modavd/internal/report"
	"modavd/internal/win"
)

func TestCLICreateReport(t *testing.T) {
	r := emu.FakeCLICreate(t)
	tmp := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "TEMP", "TMP", "APPDATA", "USERPROFILE"} {
		t.Setenv(key, tmp)
	}
	t.Setenv("ANDROID_ADB_LOG_PATH", "")
	oldHelper, oldLang := win.OrphanHelper, i18n.Current()
	t.Cleanup(func() { host.SetOrphanHelper(oldHelper); i18n.Set(oldLang) })
	t.Setenv(i18n.EnvVar, "")
	var stderr bytes.Buffer
	if code := cli.Main([]string{"create", "--root", r.Dir, "--index", "6", "--no-bridge", "--json"}, strings.NewReader(""), io.Discard, &stderr); code != 0 {
		t.Fatalf("create exit %d: %s", code, stderr.String())
	}
	res, err := report.Collect(t.Context(), r, report.CollectOptions{Host: emptyReportHost{}, OutDir: tmp, StageDir: tmp, NoExplorer: true, Instances: []int{6}})
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(res.ZipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	data, err := fs.ReadFile(&z.Reader, "logs/mas_6-20261217-120000.log")
	if err != nil {
		t.Fatalf("%v: %v", err, res.Entries)
	}
	for _, part := range []string{"emulator output", "create instance 6 [create]", "[launch] launched (pid 34348)", "[boot] elapsed=", "[first_boot] elapsed=", "[create_stop] elapsed=", "[done]"} {
		if !bytes.Contains(data, []byte(part)) {
			t.Errorf("missing %q in %s", part, data)
		}
	}
}

// No real host queries, commands, processes or listeners during collection.
type emptyReportHost struct{}

func (emptyReportHost) OS(context.Context) (report.OSInfo, error)              { return report.OSInfo{}, nil }
func (emptyReportHost) Processors(context.Context) ([]report.Processor, error) { return nil, nil }
func (emptyReportHost) ComputerSystem(context.Context) (report.ComputerSystem, error) {
	return report.ComputerSystem{}, nil
}
func (emptyReportHost) VideoControllers(context.Context) ([]report.VideoController, error) {
	return nil, nil
}
func (emptyReportHost) OptionalFeatures(context.Context) ([]report.OptionalFeature, error) {
	return nil, nil
}
func (emptyReportHost) Antivirus(context.Context) ([]report.Antivirus, error)    { return nil, nil }
func (emptyReportHost) DiskKind(context.Context, string) (string, string, error) { return "", "", nil }
func (emptyReportHost) AppEvents(context.Context) ([]report.AppEvent, error)     { return nil, nil }
func (emptyReportHost) CurrentVersion() (report.CurrentVersion, error) {
	return report.CurrentVersion{}, nil
}
func (emptyReportHost) UninstallEntries() ([]report.UninstallEntry, error)    { return nil, nil }
func (emptyReportHost) Processes(func(string) bool) ([]report.Process, error) { return nil, nil }
func (emptyReportHost) Listeners() ([]report.Listener, error)                 { return nil, nil }
func (emptyReportHost) ProductVersion(string) (string, error)                 { return "", nil }
func (emptyReportHost) Run(context.Context, string, []string, time.Duration) (report.RunResult, error) {
	return report.RunResult{}, nil
}
func (emptyReportHost) Drive(string) (report.Drive, error) { return report.Drive{}, nil }
