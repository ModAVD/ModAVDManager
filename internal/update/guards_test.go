package update

// The checks that need no platform files: the release note's machine line, the minimum updater version, the
// classic-instance scan and the Next-only package declaration. They run on every CI platform.

import (
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/jsonord"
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
			if got := parseMachineLine(tc.note); got != tc.want {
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
		{"older", Version{0, 52, 0}, "v0.53.0", Version{0, 53, 0}, true},
		{"equal", Version{0, 53, 0}, "v0.53.0", Version{}, false},
		{"newer", Version{0, 54, 0}, "v0.53.0", Version{}, false},
		{"newer patch", Version{0, 53, 1}, "v0.53.0", Version{}, false},
		{"no minimum", Version{0, 52, 0}, "", Version{}, false},
		{"malformed minimum", Version{0, 52, 0}, "0.53", Version{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, blocked := minUpdaterBlocked(tc.local, tc.min)
			if blocked != tc.blocks || got != tc.want {
				t.Fatalf("minUpdaterBlocked(%v, %q) = %v %v, want %v %v", tc.local, tc.min, got, blocked, tc.want, tc.blocks)
			}
		})
	}
}

func instancesOf(t *testing.T, body string) *jsonord.Obj {
	t.Helper()
	v, err := jsonord.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return v.Obj().Get("instances").Obj()
}

func TestClassicInstances(t *testing.T) {
	instances := instancesOf(t, `{"instances":{
		"0":{"memoryMb":4096},
		"1":{"engine":"next"},
		"2":{"engine":"classic"},
		"3":{"engine":"future"},
		"4":5,
		"6":{"engine":"next"},
		"x":{"memoryMb":1}
	}}`)
	if got := classicInstances(instances); len(got) != 4 || got[0] != 0 || got[1] != 2 || got[2] != 3 || got[3] != 4 {
		t.Fatalf("classicInstances = %v, want [0 2 3 4]", got)
	}
	if got := classicInstances(instancesOf(t, `{}`)); len(got) != 0 {
		t.Fatalf("no instances: %v", got)
	}
	if got := classicInstances(instancesOf(t, `{"instances":{"1":{"engine":"next"}}}`)); len(got) != 0 {
		t.Fatalf("only Next: %v", got)
	}
	if got := classicInstances(nil); len(got) != 0 {
		t.Fatalf("nil: %v", got)
	}
}

func TestNextOnlyError(t *testing.T) {
	if err := nextOnlyError(nil); err != nil {
		t.Fatalf("no classic instances: %v", err)
	}
	err := nextOnlyError([]int{2, 7})
	if errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("code: %v", err)
	}
	for _, part := range []string{"只带新引擎", "2 台安卓 14 实例", "编号 2、7", "开不了机"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("message %q lacks %q", err.Error(), part)
		}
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
