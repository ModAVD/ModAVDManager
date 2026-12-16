package report

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

func readZipEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	files := map[string][]byte{}
	for _, e := range z.File {
		r, err := e.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name] = b
	}
	return files
}

// The raw Android diagnostics (DropBox text, the full bug report) live under crash/, which the privacy note says
// not to publish: following the note and deleting crash/ leaves no copy of them in the package.
func TestAndroidDiagnosticsStayOutOfPublishableFiles(t *testing.T) {
	const marker = "SECRET-ANDROID-DIAGNOSTIC-MARKER"
	stamp := "2026-01-10 08:00:00"
	br := testZip(t, "bugreport.txt", "system report "+marker)
	exec := map[string]struct{ B64 string }{
		"cat '/data/local/tmp/br.zip'": {B64: base64.StdEncoding.EncodeToString(br)},
	}
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: stamp + " data_app_crash (text, 20 bytes)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print " + stamp + " data_app_crash": dropboxPrint(stamp, "data_app_crash", "crash body "+marker),
		"bugreportz -p": {Out: "BEGIN:/data/local/tmp/br.zip\nOK:/data/local/tmp/br.zip\n"},
	}
	adb := adbWith(t, shell, exec)
	c := runningCollector(t, adb)
	c.opt.BugReport = true
	if err := c.live(); err != nil {
		t.Fatal(err)
	}

	out := testutil.TempDir(t)
	all := filepath.Join(out, "all.zip")
	if _, err := zipStage(context.Background(), all, c.stage); err != nil {
		t.Fatal(err)
	}
	marked := map[string]bool{}
	for name, b := range readZipEntries(t, all) {
		if bytes.Contains(b, []byte(marker)) {
			marked[name] = true
		}
	}
	for _, want := range []string{"crash/android/mas_1-dropbox.txt", "crash/android/mas_1-bugreport.zip"} {
		if !marked[want] {
			t.Errorf("%s does not have the marker; entries with it: %v", want, marked)
		}
	}
	for name := range marked {
		if strings.HasPrefix(name, "live/") || name == "summary.txt" {
			t.Errorf("publishable entry %s has the raw diagnostic marker", name)
		}
	}

	// what the note says to do before publishing
	if err := os.RemoveAll(filepath.Join(c.stage, "crash")); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(out, "public.zip")
	if _, err := zipStage(context.Background(), pub, c.stage); err != nil {
		t.Fatal(err)
	}
	for name, b := range readZipEntries(t, pub) {
		if bytes.Contains(b, []byte(marker)) {
			t.Errorf("%s still has the marker after crash/ is deleted", name)
		}
	}
}

// A failed collection keeps its raw error text under crash/ as well: live/, summary.txt and the log summary only
// say the stage, the exit code and a fixed reason.
func TestAndroidFailureErrorsStayOutOfPublishableFiles(t *testing.T) {
	const marker = "SECRET-ANDROID-ERROR-MARKER"
	stamp := "2026-01-10 08:00:00"
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: stamp + " data_app_crash (text, 20 bytes)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print " + stamp + " data_app_crash": {Err: "error " + marker, Exit: intp(1)},
		"bugreportz -p": {Out: "FAIL:" + marker + "\n", Err: "error " + marker, Exit: intp(1)},
	}
	adb := adbWith(t, shell, nil)
	c := runningCollector(t, adb)
	c.opt.BugReport = true
	if err := c.live(); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{
		filepath.Join(c.stage, "crash", "android", "mas_1-dropbox-errors.txt"),
		filepath.Join(c.stage, "crash", "android", "mas_1-bugreport-errors.txt"),
	} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), marker) {
			t.Errorf("%s does not keep the raw error:\n%s", p, b)
		}
	}
	for _, p := range []string{
		filepath.Join(c.stage, "live", "mas_1-dropbox.txt"),
	} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), marker) {
			t.Errorf("%s has the raw error marker:\n%s", p, b)
		}
	}
	if s := strings.Join(c.lines, "\n"); strings.Contains(s, marker) {
		t.Errorf("the summary has the raw error marker:\n%s", s)
	}

	out := testutil.TempDir(t)
	all := filepath.Join(out, "all.zip")
	if _, err := zipStage(context.Background(), all, c.stage); err != nil {
		t.Fatal(err)
	}
	for name, b := range readZipEntries(t, all) {
		if bytes.Contains(b, []byte(marker)) && !strings.HasPrefix(name, "crash/") {
			t.Errorf("%s has the raw error marker", name)
		}
	}

	// what the note says to do before publishing
	if err := os.RemoveAll(filepath.Join(c.stage, "crash")); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(out, "public.zip")
	if _, err := zipStage(context.Background(), pub, c.stage); err != nil {
		t.Fatal(err)
	}
	for name, b := range readZipEntries(t, pub) {
		if bytes.Contains(b, []byte(marker)) {
			t.Errorf("%s still has the marker after crash/ is deleted", name)
		}
	}
}
