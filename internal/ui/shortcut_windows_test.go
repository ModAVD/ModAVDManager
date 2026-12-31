package ui

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"modavd/internal/appicons"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// shortcutHarness is a harness whose root has spaces and Chinese in its path, with a desktop and a manager of its own,
// and these apps in the stored list of instance 3, which is off.
func shortcutHarness(t *testing.T, mod func(*Options), apps ...appicons.App) (h *harness, desk, exe string) {
	t.Helper()
	dir := filepath.Join(testutil.TempDir(t), "模拟器 根 目录")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	h = newHarness(t, func(o *Options) {
		o.Root = r
		if mod != nil {
			mod(o)
		}
	})
	desk = filepath.Join(testutil.TempDir(t), "桌面 Desktop")
	exe = filepath.Join(testutil.TempDir(t), "管理器 目录", "ModAVD.exe")
	for _, dir := range []string{desk, filepath.Dir(exe)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(exe, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.s.desktopDir = func() (string, string) { return desk, "" }
	h.s.executable = func() (string, error) { return exe, nil }
	storeApps(t, h, apps...)
	return h, desk, exe
}

func storeApps(t *testing.T, h *harness, apps ...appicons.App) {
	t.Helper()
	seedInstanceMeta(t, h, 3)
	owner, _ := appicons.Owner(h.s.root, 3)
	if _, err := appicons.Save(h.s.root, 3, owner, apps, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func appIcon(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, appicons.IconEdge, appicons.IconEdge))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func send(t *testing.T, h *harness, app string) string {
	t.Helper()
	var out struct{ Name string }
	expect(t, h.do("POST", "/api/instances/3/shortcut", map[string]string{"app": app}), http.StatusOK, &out)
	return out.Name
}

func readBack(t *testing.T, path string) shortcut {
	t.Helper()
	sc, err := readShortcut(path)
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func TestShortcutCreate(t *testing.T) {
	h, desk, exe := shortcutHarness(t, nil,
		appicons.App{Package: "com.example.game", Name: "明日方舟", Icon: appIcon(t)},
		appicons.App{Package: "com.example.plain", Name: "无图标"})
	var info struct {
		DesktopShortcut bool `json:"desktop_shortcut"`
	}
	expect(t, h.do("GET", "/api/info", nil), http.StatusOK, &info)
	if !info.DesktopShortcut {
		t.Fatal("not offered")
	}

	if name := send(t, h, "com.example.game"); name != "明日方舟 - emu-3" {
		t.Fatal(name)
	}
	list := appicons.Load(h.s.root, 3).Apps
	hash := list[slices.IndexFunc(list, func(a appicons.Entry) bool { return a.Package == "com.example.game" })].Icon
	got := readBack(t, filepath.Join(desk, "明日方舟 - emu-3.lnk"))
	want := []string{"--root", h.s.root.Dir, "--start", "3", "--launch", "com.example.game"}
	ico := filepath.Join(h.s.root.AppIconsDir(), hash+".ico")
	if !sameFile(t, got.Target, exe) || !slices.Equal(got.Args, want) || got.Dir != h.s.root.Dir || got.Icon != ico || got.IconIndex != 0 {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(ico); err != nil {
		t.Fatal(err)
	}

	// no icon stored: the manager's own
	send(t, h, "com.example.plain")
	if got := readBack(t, filepath.Join(desk, "无图标 - emu-3.lnk")); !sameFile(t, got.Icon, exe) || got.IconIndex != 0 {
		t.Fatalf("%+v", got)
	}
	// the stored picture is gone: the same
	if err := os.Remove(filepath.Join(h.s.root.AppIconsDir(), hash+".png")); err != nil {
		t.Fatal(err)
	}
	send(t, h, "com.example.game")
	if got := readBack(t, filepath.Join(desk, "明日方舟 - emu-3.lnk")); !sameFile(t, got.Icon, exe) {
		t.Fatalf("%+v", got)
	}
	wantFiles(t, desk, "明日方舟 - emu-3.lnk", "无图标 - emu-3.lnk")
}

// sameFile: a path that was read back may be spelled out where ours has a short name.
func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	x, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(x, y)
}

// A program whose path has short (8.3) names is stored spelled out, and is still known as the same.
func TestShortcutShortPath(t *testing.T) {
	h, desk, exe := shortcutHarness(t, nil, appicons.App{Package: "com.example.a", Name: "A"})
	long, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 32768)
	if _, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf))); err != nil {
		t.Fatal(err)
	}
	short := windows.UTF16ToString(buf)
	if short == exe {
		t.Skip("this drive makes no short names")
	}
	h.s.executable = func() (string, error) { return short, nil }
	if a, again := send(t, h, "com.example.a"), send(t, h, "com.example.a"); a != "A - emu-3" || again != a {
		t.Fatal(a, again)
	}
	wantFiles(t, desk, "A - emu-3.lnk")
	if got := readBack(t, filepath.Join(desk, "A - emu-3.lnk")); !sameFile(t, got.Target, exe) {
		t.Fatal(got.Target)
	}
}

// A shortcut that cannot be shown leaves nothing hidden behind, and the one it was to replace as it was.
func TestShortcutNotShown(t *testing.T) {
	h, desk, _ := shortcutHarness(t, nil, appicons.App{Package: "com.example.a", Name: "A"})
	real := setFileAttributes
	t.Cleanup(func() { setFileAttributes = real })
	fail := func(*uint16, uint32) error { return windows.ERROR_ACCESS_DENIED }
	setFileAttributes = fail
	expectError(t, h.do("POST", "/api/instances/3/shortcut", `{"app":"com.example.a"}`), http.StatusInternalServerError, errs.Internal)
	wantFiles(t, desk)
	setFileAttributes = real
	file := filepath.Join(desk, send(t, h, "com.example.a")+".lnk")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	setFileAttributes = fail
	expectError(t, h.do("POST", "/api/instances/3/shortcut", `{"app":"com.example.a"}`), http.StatusInternalServerError, errs.Internal)
	wantFiles(t, desk, filepath.Base(file))
	if after, err := os.ReadFile(file); err != nil || !bytes.Equal(after, before) {
		t.Fatal("changed", err)
	}
}

// Arguments come back as they were given, whatever a command line makes of them.
func TestShortcutQuoting(t *testing.T) {
	dir := testutil.TempDir(t)
	file := filepath.Join(dir, "引号 测试.lnk")
	want := shortcut{Target: filepath.Join(dir, "a b.exe"), Dir: dir, Icon: filepath.Join(dir, "图 标.ico"),
		Args: []string{"--root", `D:\`, `D:\空 格\`, `say "hi"`, `tail\"`, "", "中文", "a\tb"}}
	if err := writeShortcut(file, want); err != nil {
		t.Fatal(err)
	}
	// the target is not there, so its path is stored as given when the folder's own is
	if got := readBack(t, file); !strings.EqualFold(filepath.Base(got.Target), filepath.Base(want.Target)) || got.Dir != want.Dir || got.Icon != want.Icon || !slices.Equal(got.Args, want.Args) {
		t.Fatalf("%+v", got)
	}
}

func TestShortcutSameName(t *testing.T) {
	h, desk, exe := shortcutHarness(t, nil,
		appicons.App{Package: "com.example.a", Name: "游戏"},
		appicons.App{Package: "com.example.b", Name: "游戏"})
	first := filepath.Join(desk, "游戏 - emu-3.lnk")

	// its own is written over
	if a, again := send(t, h, "com.example.a"), send(t, h, "com.example.a"); a != "游戏 - emu-3" || again != a {
		t.Fatal(a, again)
	}
	wantFiles(t, desk, "游戏 - emu-3.lnk")

	// another app of the same name gets a number, and keeps it
	if b, again := send(t, h, "com.example.b"), send(t, h, "com.example.b"); b != "游戏 - emu-3 (2)" || again != b {
		t.Fatal(b, again)
	}
	// its numbered one is found also once the first name is free again
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	if b := send(t, h, "com.example.b"); b != "游戏 - emu-3 (2)" {
		t.Fatal(b)
	}

	// what is not the manager's shortcut of this root, instance and app is left as it is
	args := func(dir, i, app string, more ...string) []string {
		return append([]string{"--root", dir, "--start", i, "--launch", app}, more...)
	}
	own := args(h.s.root.Dir, "3", "com.example.a")
	for name, other := range map[string]shortcut{
		"another program":         {Target: filepath.Join(desk, "other.exe"), Args: own},
		"the same name elsewhere": {Target: filepath.Join(desk, "ModAVD.exe"), Args: own},
		"one argument more":       {Target: exe, Args: args(h.s.root.Dir, "3", "com.example.a", "--no-window")},
		"instance given twice":    {Target: exe, Args: args(h.s.root.Dir, "3", "com.example.a", "--start", "4")},
		"app given twice":         {Target: exe, Args: args(h.s.root.Dir, "3", "com.example.a", "--launch", "com.example.b")},
		"another order":           {Target: exe, Args: []string{"--start", "3", "--root", h.s.root.Dir, "--launch", "com.example.a"}},
		"another root":            {Target: exe, Args: args(`D:\别的根`, "3", "com.example.a")},
		"another instance":        {Target: exe, Args: args(h.s.root.Dir, "4", "com.example.a")},
		"no arguments":            {Target: exe},
		"not a shortcut":          {},
	} {
		if name == "not a shortcut" {
			if err := os.WriteFile(first, []byte("mine"), 0o644); err != nil {
				t.Fatal(err)
			}
		} else if err := writeShortcut(first, other); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(first)
		if err != nil {
			t.Fatal(err)
		}
		if a := send(t, h, "com.example.a"); a != "游戏 - emu-3 (3)" {
			t.Fatal(name, a)
		}
		if after, err := os.ReadFile(first); err != nil || !bytes.Equal(before, after) {
			t.Fatal(name, "was written over", err)
		}
	}
	wantFiles(t, desk, "游戏 - emu-3.lnk", "游戏 - emu-3 (2).lnk", "游戏 - emu-3 (3).lnk")

	// Windows tells no case apart in the program's path
	if err := writeShortcut(first, shortcut{Target: strings.ToUpper(exe), Args: own}); err != nil {
		t.Fatal(err)
	}
	if a := send(t, h, "com.example.a"); a != "游戏 - emu-3" {
		t.Fatal(a)
	}
	for _, file := range []string{first, filepath.Join(desk, "游戏 - emu-3 (2).lnk")} {
		wantShown(t, file)
	}

	// one that cannot be replaced: said, and nothing is left aside
	if err := os.Chmod(first, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(first, 0o644) })
	expectError(t, h.do("POST", "/api/instances/3/shortcut", `{"app":"com.example.a"}`), http.StatusInternalServerError, errs.Internal)
	wantFiles(t, desk, "游戏 - emu-3.lnk", "游戏 - emu-3 (2).lnk", "游戏 - emu-3 (3).lnk")
}

// wantShown: the file is not hidden, as it was while it was written.
func wantShown(t *testing.T, file string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	if attr, err := windows.GetFileAttributes(name); err != nil || attr&windows.FILE_ATTRIBUTE_HIDDEN != 0 {
		t.Fatal(file, attr, err)
	}
}

// Two managers, each of its own root, send to one desktop at the same moment: each gets a file of its own.
func TestShortcutTwoManagers(t *testing.T) {
	app := appicons.App{Package: "com.example.a", Name: "游戏"}
	a, desk, _ := shortcutHarness(t, nil, app)
	b, _, _ := shortcutHarness(t, nil, app)
	b.s.desktopDir = a.s.desktopDir
	files := []string{"游戏 - emu-3.lnk", "游戏 - emu-3 (2).lnk"}
	for round := range 50 {
		start, done := make(chan struct{}), make(chan struct{})
		var names [2]string
		var errs [2]error
		for k, h := range []*harness{a, b} {
			go func() {
				defer func() { done <- struct{}{} }()
				<-start
				names[k], errs[k] = h.s.createShortcut(emu.InstanceInfo{Index: 3}, appicons.Entry{Package: app.Package, Name: app.Name})
			}()
		}
		close(start)
		<-done
		<-done
		if errs[0] != nil || errs[1] != nil || names[0] == names[1] {
			t.Fatal(round, names, errs)
		}
		for k, h := range []*harness{a, b} {
			file := filepath.Join(desk, names[k]+".lnk")
			if got := readBack(t, file); got.Dir != h.s.root.Dir {
				t.Fatal(round, "written over by the other", got)
			}
			wantShown(t, file)
		}
		wantFiles(t, desk, files...)
		for _, f := range files {
			if err := os.Remove(filepath.Join(desk, f)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestShortcutRefused(t *testing.T) {
	h, desk, _ := shortcutHarness(t, nil, appicons.App{Package: "com.example.a", Name: "A"})
	for _, tc := range []struct {
		path, body string
		status     int
		code       string
	}{
		{"3", `{"app":"com.example.gone"}`, http.StatusNotFound, errs.NotFound},
		{"3", `{"app":"com.example.a/.Main"}`, http.StatusNotFound, errs.NotFound},
		{"3", `{"app":"not a package"}`, http.StatusBadRequest, "invalid_argument"},
		{"3", `{}`, http.StatusBadRequest, "invalid_argument"},
		{"3", `{"app":"com.example.a","dir":"C:\\"}`, http.StatusBadRequest, errs.Usage},
		{"4", `{"app":"com.example.a"}`, http.StatusNotFound, errs.NotFound}, // no list there
		{"-1", `{"app":"com.example.a"}`, http.StatusBadRequest, "invalid_argument"},
		{"99999", `{"app":"com.example.a"}`, http.StatusBadRequest, "invalid_argument"},
	} {
		expectError(t, h.do("POST", "/api/instances/"+tc.path+"/shortcut", tc.body), tc.status, tc.code)
	}
	wantFiles(t, desk)

	h.s.desktopDir = func() (string, string) { return "", "none" }
	expectError(t, h.do("POST", "/api/instances/3/shortcut", `{"app":"com.example.a"}`), http.StatusNotFound, errs.NotFound)
	h.s.desktopDir = func() (string, string) { return filepath.Join(desk, "gone"), "" }
	body := expectError(t, h.do("POST", "/api/instances/3/shortcut", `{"app":"com.example.a"}`), http.StatusInternalServerError, errs.Internal)
	if body.Advice == "" {
		t.Fatalf("%+v", body)
	}
	wantFiles(t, desk)
}

// A paired phone, also one that has the manager's cookie, puts nothing on the desktop, and neither does its key on the
// manager's port.
func TestShortcutNotFromAPhone(t *testing.T) {
	p := newPhoneHarness(t)
	desk := testutil.TempDir(t)
	p.s.desktopDir = func() (string, string) { return desk, "" }
	storeApps(t, p.harness, appicons.App{Package: "com.example.a", Name: "A"})
	p.pair()
	key := p.cookie
	p.cookie += "; " + p.s.cookieName() + "=" + testToken
	const app = `{"app":"com.example.a"}`
	p.want(404, "not_found", "POST", "/api/instances/3/shortcut", app)
	p.want(404, "not_found", "POST", "/r/instances/3/shortcut", app)
	expectError(t, p.do("POST", "/api/instances/3/shortcut", app, withHeader("Cookie", key)), http.StatusUnauthorized, "unauthorized")
	wantFiles(t, desk)
}

// A computer without the feature says so and writes nothing.
func TestShortcutUnsupported(t *testing.T) {
	h := newHarness(t, nil)
	h.s.shortcuts = false
	desk := testutil.TempDir(t)
	h.s.desktopDir = func() (string, string) { return desk, "" }
	expectError(t, h.do("POST", "/api/instances/3/shortcut", `{not JSON`), http.StatusUnprocessableEntity, errs.Unsupported)
	body := expectError(t, h.do("POST", "/api/instances/3/shortcut", `{"app":"com.example.app"}`), http.StatusUnprocessableEntity, errs.Unsupported)
	if body.Message == "" {
		t.Fatal("no reason")
	}
	var info struct {
		DesktopShortcut *bool `json:"desktop_shortcut"`
	}
	expect(t, h.do("GET", "/api/info", nil), http.StatusOK, &info)
	if info.DesktopShortcut != nil {
		t.Fatal("offered")
	}
	wantFiles(t, desk)
}

// wantFiles: dir holds exactly these files.
func wantFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	slices.Sort(got)
	slices.Sort(names)
	if !slices.Equal(got, names) {
		t.Fatalf("files %q, want %q", got, names)
	}
}
