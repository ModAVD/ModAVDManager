package pagestate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/testutil"
)

// useTempFile points the package at a file of its own: no test touches the user's directory.
func useTempFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(testutil.TempDir(t), "ModAVD", "page-state.json")
	oldPath, oldWait := filePath, readWait
	filePath, readWait = func() string { return path }, 200*time.Millisecond
	t.Cleanup(func() { filePath, readWait = oldPath, oldWait })
	return path
}

func defaults() State {
	return State{Layout: Layout{Mode: ModeAuto, Base: DefaultBase, Sizes: map[string]string{}, Order: []int{}}, Seen: []string{}, Apps: map[string][]string{}, PreviewFPS: DefaultPreviewFPS}
}

func someLayout() Layout {
	return Layout{Mode: ModeFree, Base: 300, Sizes: map[string]string{"0": "L", "3": "S"}, Order: []int{3, 0, 1}}
}

func save(t *testing.T, rootDir string, c Change) State {
	t.Helper()
	s, err := Save(rootDir, c)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func load(t *testing.T, rootDir string) State {
	t.Helper()
	s, err := Load(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func is(t *testing.T, got, want State) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func contents(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDefaults(t *testing.T) {
	path := useTempFile(t)
	dir := testutil.TempDir(t)
	is(t, load(t, dir), defaults())
	if err := Forget(dir, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("reading and forgetting nothing wrote the file: %v", err)
	}
}

func TestLayoutAndRemindersAreSavedApart(t *testing.T) {
	useTempFile(t)
	dir := testutil.TempDir(t)
	layout := someLayout()

	want := defaults()
	want.Layout = layout
	is(t, save(t, dir, Change{Layout: &layout}), want)
	want.Seen = []string{"drive", "job:j1"}
	is(t, save(t, dir, Change{See: []string{"drive", "job:j1"}}), want)
	is(t, load(t, dir), want)

	// the layout as a whole, not a merge: what the new one lacks is gone
	list := Layout{Mode: ModeList, Base: MinBase}
	want.Layout = Layout{Mode: ModeList, Base: MinBase, Sizes: map[string]string{}, Order: []int{}}
	is(t, save(t, dir, Change{Layout: &list}), want)

	// the reminders one by one: another page's stay, one seen again is the newest, and one can be news again
	want.Seen = []string{"job:j1", "job:j2", "drive"}
	is(t, save(t, dir, Change{See: []string{"job:j2", "drive", "job:j2", "drive"}}), want)
	want.Seen = []string{"job:j2", "drive"}
	is(t, save(t, dir, Change{Unsee: []string{"job:j1", "never"}}), want)
	want.Seen = []string{"job:j2", "drive"}
	is(t, save(t, dir, Change{See: []string{"drive"}, Unsee: []string{"drive"}}), want)
	is(t, load(t, dir), want)
}

func TestOnlyTheNewestRemindersAreKept(t *testing.T) {
	useTempFile(t)
	dir := testutil.TempDir(t)
	keys := make([]string, MaxSeen)
	for k := range keys {
		keys[k] = fmt.Sprintf("k%d", k)
	}
	save(t, dir, Change{See: keys})
	got := save(t, dir, Change{See: []string{"k0", "new"}}).Seen
	if len(got) != MaxSeen || got[0] != "k2" || !slices.Equal(got[len(got)-3:], []string{"k199", "k0", "new"}) {
		t.Fatalf("%d kept, from %s to %v", len(got), got[0], got[len(got)-3:])
	}
}

func TestRefused(t *testing.T) {
	path := useTempFile(t)
	dir := testutil.TempDir(t)
	layout := someLayout()
	before := save(t, dir, Change{Layout: &layout, See: []string{"drive"}})
	written := contents(t, path)

	bad := func(change func(*Layout)) *Layout {
		l := someLayout()
		change(&l)
		return &l
	}
	for name, l := range map[string]*Layout{
		"no mode":                bad(func(l *Layout) { l.Mode = "" }),
		"unknown mode":           bad(func(l *Layout) { l.Mode = "grid" }),
		"base too small":         bad(func(l *Layout) { l.Base = MinBase - 1 }),
		"base too large":         bad(func(l *Layout) { l.Base = MaxBase + 1 }),
		"size of no instance":    bad(func(l *Layout) { l.Sizes["10"] = "M" }),
		"size of the reserved 5": bad(func(l *Layout) { l.Sizes["5"] = "M" }),
		"size of a negative one": bad(func(l *Layout) { l.Sizes["-1"] = "M" }),
		"size of 03":             bad(func(l *Layout) { l.Sizes["03"] = "M" }),
		"size of a word":         bad(func(l *Layout) { l.Sizes["mas_1"] = "M" }),
		"unknown size":           bad(func(l *Layout) { l.Sizes["1"] = "XL" }),
		"order of no instance":   bad(func(l *Layout) { l.Order = []int{10} }),
		"order of the reserved":  bad(func(l *Layout) { l.Order = []int{5} }),
		"order below 0":          bad(func(l *Layout) { l.Order = []int{-1} }),
		"order twice":            bad(func(l *Layout) { l.Order = []int{1, 2, 1} }),
	} {
		// with a good other part: that one must not be saved either
		if _, err := Save(dir, Change{Layout: l, See: []string{"other"}}); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, s := range map[string][]string{
		"too many":  slices.Repeat([]string{"a"}, MaxSeen+1),
		"empty one": {"a", ""},
		"long one":  {strings.Repeat("长", MaxSeenLength+1)},
	} {
		l := Layout{Mode: ModeList, Base: DefaultBase}
		if _, err := Save(dir, Change{Layout: &l, See: s}); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("see, %s: %v", name, err)
		}
		if _, err := Save(dir, Change{Layout: &l, Unsee: s}); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("unsee, %s: %v", name, err)
		}
	}
	is(t, load(t, dir), before)
	if got := contents(t, path); got != written {
		t.Fatalf("a refused save wrote the file:\n%s", got)
	}

	// the limits themselves pass
	full := make([]string, MaxSeen)
	for k := range full {
		full[k] = strings.Repeat("长", MaxSeenLength-3) + fmt.Sprintf("%03d", k)
	}
	l := Layout{Mode: ModeAuto, Base: MaxBase, Sizes: map[string]string{"9": "X", "0": "M"}, Order: []int{9, 8, 7, 6, 4, 3, 2, 1, 0}}
	is(t, save(t, dir, Change{Layout: &l, See: full}), State{Layout: l, Seen: full, Apps: map[string][]string{}, PreviewFPS: DefaultPreviewFPS})
}

func TestInstallationsAreKeptApart(t *testing.T) {
	useTempFile(t)
	a, b := filepath.Join(testutil.TempDir(t), "Root"), testutil.TempDir(t)
	layout := someLayout()
	save(t, a, Change{Layout: &layout})
	is(t, load(t, b), defaults())
	save(t, b, Change{See: []string{"b"}})
	if err := Forget(b, 0); err != nil {
		t.Fatal(err)
	}
	want := defaults()
	want.Layout = layout
	is(t, load(t, a), want)
}

func TestOnePathInAnyCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("paths are told apart by case here")
	}
	useTempFile(t)
	a := filepath.Join(testutil.TempDir(t), "Root")
	seen := []string{"drive"}
	save(t, a, Change{See: seen})
	want := defaults()
	want.Seen = seen
	is(t, load(t, strings.ToUpper(a)), want)
	is(t, load(t, strings.ToLower(a)+`\`), want)
}

func TestBadFileCountsAsNone(t *testing.T) {
	path := useTempFile(t)
	dir := testutil.TempDir(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "{", "[1]", `{"roots":7}`, `{"roots":{"x":{"seen":7}}}`} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		is(t, load(t, dir), defaults())
		seen := []string{"drive"}
		save(t, dir, Change{See: seen})
		want := defaults()
		want.Seen = seen
		is(t, load(t, dir), want)
	}
}

// A part of an entry that was edited into something invalid reads as never saved; the other part stays.
func TestBadPartCountsAsNone(t *testing.T) {
	path := useTempFile(t)
	dir := testutil.TempDir(t)
	layout, seen := someLayout(), []string{"drive"}
	save(t, dir, Change{Layout: &layout, See: seen})
	text := strings.Replace(contents(t, path), `"base":300`, `"base":9000`, 1)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	want := defaults()
	want.Seen = seen
	is(t, load(t, dir), want)
}

func TestAFileThatCannotBeOpenedIsNotWrittenOver(t *testing.T) {
	path := useTempFile(t)
	dir := testutil.TempDir(t)
	// a folder in the file's place: there, but it cannot be read as a file
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); errs.CodeOf(err) != errs.Internal {
		t.Fatalf("load: %v", err)
	}
	if _, err := Save(dir, Change{See: []string{"drive"}}); errs.CodeOf(err) != errs.Internal {
		t.Fatalf("save: %v", err)
	}
	if err := Forget(dir, 1); errs.CodeOf(err) != errs.Internal {
		t.Fatalf("forget: %v", err)
	}
}

func TestOnlyTheLastInstallationsAreKept(t *testing.T) {
	useTempFile(t)
	base := testutil.TempDir(t)
	dir := func(n int) string { return filepath.Join(base, fmt.Sprintf("root%02d", n)) }
	for n := range maxRoots {
		save(t, dir(n), Change{See: []string{"a"}})
	}
	save(t, dir(0), Change{See: []string{"a"}}) // written last now: 1 is the oldest
	save(t, dir(maxRoots), Change{See: []string{"a"}})
	for n := range maxRoots + 1 {
		if kept := len(load(t, dir(n)).Seen) == 1; kept != (n != 1) {
			t.Errorf("root %d: kept %v", n, kept)
		}
	}
}

func TestForget(t *testing.T) {
	useTempFile(t)
	dir := testutil.TempDir(t)
	layout := someLayout()
	save(t, dir, Change{Layout: &layout, See: []string{"3:create:x", "drive", "30:room", "3:room", "job:3:x", "7:old"}})
	seen := []string{"drive", "30:room", "job:3:x", "7:old"}
	if err := Forget(dir, 3); err != nil {
		t.Fatal(err)
	}
	want := State{Layout: Layout{Mode: ModeFree, Base: 300, Sizes: map[string]string{"0": "L"}, Order: []int{0, 1}}, Seen: seen, Apps: map[string][]string{}, PreviewFPS: DefaultPreviewFPS}
	is(t, load(t, dir), want)
	// in the order only, then among the reminders only
	if err := Forget(dir, 1); err != nil {
		t.Fatal(err)
	}
	if err := Forget(dir, 7); err != nil {
		t.Fatal(err)
	}
	want.Layout.Order = []int{0}
	want.Seen = seen[:3]
	is(t, load(t, dir), want)
}

func TestApps(t *testing.T) {
	path := useTempFile(t)
	dir := testutil.TempDir(t)
	keep := func(apps map[string][]string) State {
		t.Helper()
		s, err := Save(dir, Change{Apps: apps})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	want := defaults()
	want.Apps = map[string][]string{"0": {"com.b", "com.a.x"}, "3": {}}
	is(t, keep(map[string][]string{"0": {"com.b", "com.a.x"}, "3": nil}), want)
	is(t, load(t, dir), want)
	written := contents(t, path)

	for name, apps := range map[string]map[string][]string{
		"no instance":    {"10": {"com.a"}},
		"the reserved":   {"5": {}},
		"03":             {"03": {}},
		"no package":     {"1": {"app"}},
		"an activity":    {"1": {"com.a/.Main"}},
		"an empty one":   {"1": {""}},
		"twice":          {"1": {"com.a", "com.b", "com.a"}},
		"too many":       {"1": slices.Repeat([]string{"com.a"}, MaxApps+1)},
		"one of two":     {"1": {"com.a"}, "2": {"com.b;reboot"}},
		"a long one":     {"1": {"com." + strings.Repeat("a", 255)}},
		"another letter": {"1": {"com.é"}},
	} {
		if _, err := Save(dir, Change{See: []string{"other"}, Apps: apps}); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := contents(t, path); got != written {
		t.Fatalf("a refused save wrote the file:\n%s", got)
	}

	// the whole part is replaced, the others stay
	layout := someLayout()
	want.Layout = layout
	is(t, save(t, dir, Change{Layout: &layout}), want)
	want.Apps = map[string][]string{"3": {"com.c"}, "7": {}}
	is(t, keep(map[string][]string{"3": {"com.c"}, "7": {}}), want)

	// a deleted instance leaves nothing, also when it has only its apps
	if err := Forget(dir, 7); err != nil {
		t.Fatal(err)
	}
	delete(want.Apps, "7")
	is(t, load(t, dir), want)
	if err := Forget(dir, 3); err != nil {
		t.Fatal(err)
	}
	if got := load(t, dir); len(got.Apps) != 0 {
		t.Fatalf("%v", got.Apps)
	}

	// edited into something invalid: as never chosen
	keep(map[string][]string{"0": {"com.a"}})
	if err := os.WriteFile(path, []byte(strings.Replace(contents(t, path), "com.a", "com", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := load(t, dir); len(got.Apps) != 0 || got.Layout.Mode != ModeFree {
		t.Fatalf("%+v", got)
	}
}

func TestPreviewFPSFromExistingFile(t *testing.T) {
	path := useTempFile(t)
	dir := testutil.TempDir(t)
	layout := someLayout()
	want := save(t, dir, Change{Layout: &layout, See: []string{"drive"}, Apps: map[string][]string{"3": {"com.x"}}})
	var raw map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(contents(t, path)), &raw); err != nil {
		t.Fatal(err)
	}
	write := func() {
		b, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		is(t, load(t, dir), want)
		if got := contents(t, path); got != string(b) {
			t.Fatal("loading an old value rewrote the file")
		}
	}
	for _, entry := range raw["roots"] {
		delete(entry, "preview_fps")
	}
	write()
	for _, entry := range raw["roots"] {
		entry["preview_fps"] = float64(24)
	}
	write()
}

func TestPreviewFPSDoesNotRewriteOtherLegacyRoot(t *testing.T) {
	path := useTempFile(t)
	first, other := testutil.TempDir(t), testutil.TempDir(t)
	save(t, first, Change{See: []string{"first"}})
	save(t, other, Change{See: []string{"other"}, Apps: map[string][]string{"3": {"com.other"}}})
	var disk map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(contents(t, path)), &disk); err != nil {
		t.Fatal(err)
	}
	otherKey := host.ManagerRootKey(other)
	if disk["roots"][otherKey] == nil {
		t.Fatal("other installation missing")
	}
	for _, e := range disk["roots"] {
		delete(e, "preview_fps")
	} // an actual legacy file had no preference
	raw, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	sixty := 60
	save(t, first, Change{PreviewFPS: &sixty})
	var after map[string]map[string]map[string]any
	if err = json.Unmarshal([]byte(contents(t, path)), &after); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after["roots"][otherKey], disk["roots"][otherKey]) {
		t.Fatalf("unrelated legacy installation was rewritten: %#v", after["roots"][otherKey])
	}
	if s := load(t, other); s.PreviewFPS != DefaultPreviewFPS {
		t.Fatalf("legacy default %d", s.PreviewFPS)
	}
}
