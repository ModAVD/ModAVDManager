package update

// The checks that need no platform files: the release note's machine line, the minimum updater version, the
// classic-instance scan and the Next-only package declaration. They run on every CI platform.

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestParseMachineLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		note string
		want machineInfo
	}{
		{"empty note", "", machineInfo{}},
		{"no machine line", "ModAVD 0.54.0\n正文", machineInfo{}},
		{"not JSON", `<!-- modavd: {oops} -->`, machineInfo{}},
		{"old fields only", `<!-- modavd: {"version":"v0.54.0","min_automas":"5.8.0"} -->` + "\n正文",
			machineInfo{minAutoMAS: "5.8.0"}},
		{"min_updater", `<!-- modavd: {"min_updater":"v0.53.0"} -->`, machineInfo{minUpdater: "v0.53.0"}},
		{"min_updater without v", `<!-- modavd: {"min_updater":"0.53.0"} -->`, machineInfo{minUpdater: "0.53.0"}},
		{"min_updater not a version", `<!-- modavd: {"min_updater":"0.53"} -->`, machineInfo{}},
		{"min_updater not a string", `<!-- modavd: {"min_updater":53} -->`, machineInfo{}},
		{"next_only true", `<!-- modavd: {"next_only":true} -->`, machineInfo{nextOnly: true}},
		{"next_only false", `<!-- modavd: {"next_only":false} -->`, machineInfo{}},
		{"next_only as a string", `<!-- modavd: {"next_only":"true"} -->`, machineInfo{}},
		{"everything, CRLF", "<!-- modavd: {\"min_automas\":\"5.8.0\",\"min_updater\":\"v0.53.0\",\"next_only\":true} -->\r\n正文",
			machineInfo{minAutoMAS: "5.8.0", minUpdater: "v0.53.0", nextOnly: true}},
		{"only the first line counts", "正文\n<!-- modavd: {\"next_only\":true} -->", machineInfo{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseMachineLine(tc.note, nil); got != tc.want {
				t.Fatalf("parseMachineLine(%q) = %+v, want %+v", tc.note, got, tc.want)
			}
		})
	}
}

func TestMinUpdaterBlocked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		local  Version
		min    string
		want   Version
		blocks bool
	}{
		{"older", releaseVersion(0, 52, 0), "v0.53.0", releaseVersion(0, 53, 0), true},
		{"equal", releaseVersion(0, 53, 0), "v0.53.0", Version{}, false},
		{"newer", releaseVersion(0, 54, 0), "v0.53.0", Version{}, false},
		{"newer patch", releaseVersion(0, 53, 1), "v0.53.0", Version{}, false},
		{"no minimum", releaseVersion(0, 52, 0), "", Version{}, false},
		{"malformed minimum", releaseVersion(0, 52, 0), "0.53", Version{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, blocked := minUpdaterBlocked(tc.local, true, tc.min)
			if blocked != tc.blocks || got != tc.want {
				t.Fatalf("minUpdaterBlocked(%v, %q) = %v %v, want %v %v", tc.local, tc.min, got, blocked, tc.want, tc.blocks)
			}
		})
	}
}

func TestMalformedMinUpdaterWarns(t *testing.T) {
	for _, raw := range []string{`"v0.53.0-beta.1"`, `"0.53.0+x"`, `""`, "53", "null"} {
		var warnings []string
		log := logx.New(func(level logx.Level, msg string) {
			if level == logx.Warn {
				warnings = append(warnings, msg)
			}
		})
		info := parseMachineLine(`<!-- modavd: {"min_updater":`+raw+`,"next_only":true} -->`, log)
		if info.minUpdater != "" || !info.nextOnly || len(warnings) != 1 || !strings.Contains(warnings[0], "min_updater") {
			t.Fatalf("min_updater=%s: %+v warnings=%v", raw, info, warnings)
		}
	}
}

func TestMirrorMachineLine(t *testing.T) {
	const body = `{"code":0,"data":{"version_name":"v0.54.0","release_note":"<!-- modavd: {\"min_automas\":\"5.8.0\",\"min_updater\":\"0.53.0\",\"next_only\":true} -->\r\nNotes"}}`
	u := &Updater{Root: &root.Root{Dir: t.TempDir()}, httpClient: &http.Client{Transport: sourceTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Request: req, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	r, err := u.mirrorLatest(context.Background(), "", nil)
	if err != nil || r.source != SourceMirrorChyan || r.minUpdater != "0.53.0" || !r.nextOnly || r.minAutoMAS != "5.8.0" {
		t.Fatalf("MirrorChyan: %+v %v", r, err)
	}
}

func manifestObj(t *testing.T, body string) (*jsonord.Obj, map[string]fileSpec) {
	t.Helper()
	v, err := jsonord.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	m := v.Obj()
	files, err := manifestFiles(m)
	if err != nil {
		t.Fatal(err)
	}
	return m, files
}

func TestPackageNextOnly(t *testing.T) {
	sum := strings.Repeat("a", 64)
	file := func(rel string) string {
		return `"` + rel + `":{"size":1,"sha256":"` + sum + `"}`
	}
	nextLauncher := "sdk/emulator/" + root.NextEngineDir + "/" + root.NextEngineLauncher
	nextOnly := `{"schema":1,"window":{"file":"` + root.StandaloneWindowExe + `"},
		"engine_next":{"version":"v0.54.0"},
		"files":{` + file(nextLauncher) + `,` + file("sdk/emulator/window/"+root.WindowProgramName) + `}}`
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"Next only", nextOnly, true},
		{"a classic file", `{"schema":1,"window":{"file":"` + root.StandaloneWindowExe + `"},
			"engine_next":{"version":"v0.54.0"},
			"files":{` + file(nextLauncher) + `,` + file("sdk/emulator/emulator.exe") + `}}`, false},
		{"no Next engine version", `{"schema":1,"window":{"file":"` + root.StandaloneWindowExe + `"},
			"files":{` + file(nextLauncher) + `}}`, false},
		{"no standalone window", `{"schema":1,"window":{"file":"` + root.WindowProgramName + `"},
			"engine_next":{"version":"v0.54.0"},
			"files":{` + file(nextLauncher) + `}}`, false},
		{"wrong schema", `{"schema":2,"window":{"file":"` + root.StandaloneWindowExe + `"},
			"engine_next":{"version":"v0.54.0"},
			"files":{` + file(nextLauncher) + `}}`, false},
		{"Next launcher not listed", `{"schema":1,"window":{"file":"` + root.StandaloneWindowExe + `"},
			"engine_next":{"version":"v0.54.0"},
			"files":{` + file("sdk/emulator/window/"+root.WindowProgramName) + `}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, files := manifestObj(t, tc.body)
			if got := packageNextOnly(m, files); got != tc.want {
				t.Fatalf("packageNextOnly = %v, want %v", got, tc.want)
			}
		})
	}
	if packageNextOnly(nil, nil) {
		t.Fatal("no manifest is not Next-only")
	}
}

func TestConfigNamesNext(t *testing.T) {
	ini := func(kv ...string) *avd.Ini {
		cfg := avd.NewIni()
		for k := 0; k+1 < len(kv); k += 2 {
			cfg.Set(kv[k], kv[k+1])
		}
		return cfg
	}
	for _, tc := range []struct {
		name string
		cfg  *avd.Ini
		want bool
	}{
		{"nil config", nil, false},
		{"empty config", ini(), false},
		{"classic image", ini("image.sysdir.1", `system-images\android-34\google_apis\x86_64\`), false},
		{"new image", ini("image.sysdir.1", `system-images\android-37.0\google_apis_playstore\x86_64\`), true},
		{"new image, upper case, slashes", ini("image.sysdir.1", "System-Images/Android-37.0/google_apis/x86_64"), true},
		{"new target only", ini("target", "android-37"), true},
		{"classic target", ini("target", "android-34"), false},
		{"conflicting classic image", ini("target", "android-37", "image.sysdir.1", "system-images/android-34/google_apis/x86_64"), false},
		{"conflicting classic target", ini("target", "android-34", "image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := configNamesNext(tc.cfg); got != tc.want {
				t.Fatalf("configNamesNext = %v, want %v", got, tc.want)
			}
		})
	}
}

// The recheck before a staged package is swapped in is not platform specific: the Windows install, the hand-off and
// macOS's native install all call it. Pure files, so it runs on every CI platform.
func TestRecheckMinUpdater(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(`{"version":"v0.36.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	u := New(r, nil, Options{})
	if v, ok := LocalVersion(r); !ok || v != releaseVersion(0, 36, 0) {
		t.Fatalf("local version %v %v", v, ok)
	}
	staged := releaseVersion(0, 37, 0)
	fresh := func(latest, min string) *Status {
		return &Status{Checked: true, LatestVersion: latest, RequiredUpdater: min}
	}
	if err := os.MkdirAll(u.l.dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		saved  *release // what the last check saw, nil for none
		st     *Status
		refuse bool
	}{
		{"nothing known", nil, &Status{}, false},
		{"fresh note asks for more", nil, fresh("v0.37.0", "v0.37.0"), true},
		{"fresh note is satisfied", nil, fresh("v0.37.0", "v0.36.0"), false},
		{"fresh note is about another version", nil, fresh("v0.38.0", "v0.38.0"), false},
		{"saved note asks for more", &release{version: staged, minUpdater: "v0.37.0"}, &Status{}, true},
		{"saved note is satisfied", &release{version: staged, minUpdater: "v0.36.0"}, &Status{}, false},
		{"saved note is about another version", &release{version: releaseVersion(0, 38, 0), minUpdater: "v0.38.0"}, &Status{}, false},
		{"fresh note wins over a saved one", &release{version: staged, minUpdater: "v0.37.0"}, fresh("v0.37.0", ""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			os.Remove(u.l.latestNotesPath())
			if tc.saved != nil {
				u.saveLatestNotes(tc.saved)
			}
			err := u.recheckMinUpdater(tc.st, staged)
			if tc.refuse != (err != nil) || (err != nil && errs.CodeOf(err) != errs.NotReady) {
				t.Fatalf("recheck: %v, want refuse=%v", err, tc.refuse)
			}
		})
	}
	os.WriteFile(u.l.latestNotesPath(), []byte("{broken"), 0o644)
	if err := u.recheckMinUpdater(&Status{}, staged); err != nil {
		t.Fatalf("a damaged record must not refuse: %v", err)
	}
}
