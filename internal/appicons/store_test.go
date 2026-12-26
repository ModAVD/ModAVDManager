package appicons

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func testRoot(t *testing.T) *root.Root {
	t.Helper()
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// instance creates the metadata of instance i, created at createdAt.
func instance(t *testing.T, r *root.Root, i int, createdAt string) {
	t.Helper()
	if err := r.UpdateInstanceMeta(i, map[string]*jsonord.Value{"createdAt": jsonord.NewString(createdAt)}); err != nil {
		t.Fatal(err)
	}
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func pictures(t *testing.T, r *root.Root) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(r.AppIconsDir(), "*.png"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		out = append(out, strings.TrimSuffix(filepath.Base(f), ".png"))
	}
	slices.Sort(out)
	return out
}

func sorted(s ...string) []string { slices.Sort(s); return s }

func save(t *testing.T, r *root.Root, i int, apps ...App) bool {
	t.Helper()
	owner, ok := Owner(r, i)
	if !ok {
		t.Fatalf("no instance %d", i)
	}
	changed, err := Save(r, i, owner, apps, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func TestSaveAndLoad(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "2026-01-01T00:00:00")
	a, b := testPNG(t, IconEdge, 1), testPNG(t, IconEdge, 2)
	apps := []App{
		{Package: "com.system.clock", Name: "Clock", System: true, Icon: b},
		{Package: "com.example.zed", Name: "zed", Icon: a},
		{Package: "com.example.alpha", Name: "Beta", Icon: a}, // the same picture as zed
		{Package: "com.example.aaa"},                          // no name, no icon
		{Package: "com.example.small", Name: "small", Icon: testPNG(t, 72, 3)},
		{Package: "com.example.text", Name: "text", Icon: []byte("<svg/>")},
		{Package: "com.example.cut", Name: "cut", Icon: a[:len(a)-20]},
		{Package: "com.example.big", Name: "big", Icon: append(bytes.Clone(a), make([]byte, MaxIconBytes)...)},
	}
	if !save(t, r, 0, apps...) {
		t.Fatal("the first save is a change")
	}
	l := Load(r, 0)
	if l.At != "2026-01-02T03:04:05Z" {
		t.Fatal(l.At)
	}
	var got []string
	for _, e := range l.Apps {
		got = append(got, e.Package+":"+e.Icon)
	}
	want := []string{"com.example.alpha:" + hashOf(a), "com.example.big:", "com.example.aaa:", "com.example.cut:",
		"com.example.small:", "com.example.text:", "com.example.zed:" + hashOf(a), "com.system.clock:" + hashOf(b)}
	// by the name shown: Beta, big, com.example.aaa, cut, small, text, zed; system apps last
	if !slices.Equal(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	if got := pictures(t, r); !slices.Equal(got, sorted(hashOf(a), hashOf(b))) {
		t.Fatal("pictures:", got)
	}
	if data, err := Image(r, hashOf(a)); err != nil || !bytes.Equal(data, a) {
		t.Fatal(err)
	}
	if save(t, r, 0, apps...) {
		t.Fatal("the same apps are no change")
	}
	apps[1].Name = "renamed"
	if !save(t, r, 0, apps...) {
		t.Fatal("a new name is a change")
	}
}

func TestSaveRepairsADamagedPicture(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "x")
	a := testPNG(t, IconEdge, 1)
	save(t, r, 0, App{Package: "com.example.a", Icon: a})
	path := filepath.Join(r.AppIconsDir(), hashOf(a)+".png")
	if err := os.WriteFile(path, make([]byte, len(a)), 0o644); err != nil {
		t.Fatal(err)
	}
	save(t, r, 0, App{Package: "com.example.a", Icon: a})
	if data, err := Image(r, hashOf(a)); err != nil || !bytes.Equal(data, a) {
		t.Fatal("not written again", err)
	}
}

func TestUnnamedPicturesAreRemoved(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "zero")
	instance(t, r, 1, "one")
	a, b, c := testPNG(t, IconEdge, 1), testPNG(t, IconEdge, 2), testPNG(t, IconEdge, 3)
	save(t, r, 0, App{Package: "com.example.a", Icon: a}, App{Package: "com.example.b", Icon: b})
	save(t, r, 1, App{Package: "com.example.b", Icon: b})
	left := filepath.Join(r.AppIconsDir(), "123.tmp")
	other := filepath.Join(r.AppIconsDir(), "notes.png")
	for _, p := range []string{left, other} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	save(t, r, 0, App{Package: "com.example.c", Icon: c})
	if got := pictures(t, r); !slices.Equal(got, sorted(hashOf(b), hashOf(c), "notes")) {
		t.Fatal("after a new list:", got)
	}
	if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a temporary file is left")
	}
	if err := Remove(r, 1); err != nil {
		t.Fatal(err)
	}
	if got := pictures(t, r); !slices.Equal(got, sorted(hashOf(c), "notes")) {
		t.Fatal("after removing 1:", got)
	}
	if l := Load(r, 1); l.At != "" || l.Apps != nil {
		t.Fatal("1 still has a list")
	}
	// A list that cannot be read: nothing is removed, since what it names is unknown.
	if err := os.WriteFile(filepath.Join(r.AppIconsDir(), "mas_7.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Remove(r, 0); err != nil {
		t.Fatal(err)
	}
	if got := pictures(t, r); !slices.Equal(got, sorted(hashOf(c), "notes")) {
		t.Fatal("beside a bad list:", got)
	}
}

func TestIdentity(t *testing.T) {
	r := testRoot(t)
	if _, ok := Owner(r, 0); ok {
		t.Fatal("instance 0 of an empty root")
	}
	// Removing and copying where nothing was ever stored leaves the root alone.
	if err := Remove(r, 0); err != nil {
		t.Fatal(err)
	}
	if err := Copy(r, 0, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.AppIconsDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the folder was made for nothing")
	}
	// An instance AUTO-MAS made has no metadata: its ini file says it is there.
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	ini := filepath.Join(r.AvdHome(), root.AvdName(2)+".ini")
	if err := os.WriteFile(ini, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	save(t, r, 2, App{Package: "com.example.a"})
	if len(Load(r, 2).Apps) != 1 {
		t.Fatal("no list for an instance without metadata")
	}
	// The index taken again by a new instance: the old list is not its.
	instance(t, r, 2, "new")
	if l := Load(r, 2); l.At != "" || l.Apps != nil {
		t.Fatal("another instance's list:", l)
	}
	// Deleted while it was being asked, or deleted and made again: nothing is stored.
	for _, owner := range []string{"old", ""} {
		if _, err := Save(r, 2, owner, []App{{Package: "com.example.a"}}, time.Now()); !errors.Is(err, ErrGone) {
			t.Fatal(owner, err)
		}
	}
	if _, err := Save(r, 3, "", []App{{Package: "com.example.a"}}, time.Now()); !errors.Is(err, ErrGone) {
		t.Fatal(err)
	}
}

func TestCopy(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "zero")
	instance(t, r, 1, "one")
	a := testPNG(t, IconEdge, 1)
	save(t, r, 0, App{Package: "com.example.a", Name: "A", Icon: a})
	if err := Copy(r, 0, 1); err != nil {
		t.Fatal(err)
	}
	if l := Load(r, 1); !slices.Equal(l.Apps, Load(r, 0).Apps) || l.At == "" || l.Instance != "one" {
		t.Fatal("copy:", l)
	}
	// The source's deletion leaves the copy its pictures.
	if err := Remove(r, 0); err != nil {
		t.Fatal(err)
	}
	if got := pictures(t, r); !slices.Equal(got, []string{hashOf(a)}) {
		t.Fatal(got)
	}
	// A source without a list clears what an earlier instance of the copy's index left.
	instance(t, r, 2, "two")
	if err := Copy(r, 2, 1); err != nil {
		t.Fatal(err)
	}
	if l := Load(r, 1); l.At != "" || len(pictures(t, r)) != 0 {
		t.Fatal("left over:", l)
	}
}

func TestImageServesOnlyPictures(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "x")
	a := testPNG(t, IconEdge, 1)
	save(t, r, 0, App{Package: "com.example.a", Icon: a})
	secret := filepath.Join(r.Dir, "secret.png")
	if err := os.WriteFile(secret, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	huge := strings.Repeat("a", 64)
	if err := os.WriteFile(filepath.Join(r.AppIconsDir(), huge+".png"), make([]byte, MaxIconBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{"", "../secret", `..\secret`, "mas_0.json", ".lock", huge, strings.Repeat("b", 64),
		strings.ToUpper(hashOf(a)), hashOf(a) + ".png", hashOf(a)[:63]} {
		if data, err := Image(r, hash); err == nil {
			t.Errorf("%q served %d bytes", hash, len(data))
		}
	}
}

// A picture is written before the list that names it: saves and removals at once must not take it away in between.
func TestConcurrentSaveAndRemove(t *testing.T) {
	r := testRoot(t)
	for i := range 4 {
		instance(t, r, i, "x")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := range 4 {
		icon := testPNG(t, IconEdge, uint8(10+i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range 10 {
				if _, err := Save(r, i, "x", []App{{Package: "com.example.a", Icon: icon}}, time.Now()); err != nil {
					errs <- err
				}
				if n%3 == 0 {
					if err := Remove(r, (i+1)%4); err != nil {
						errs <- err
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	for i := range 4 {
		for _, e := range Load(r, i).Apps {
			if _, err := Image(r, e.Icon); err != nil {
				t.Errorf("instance %d names a picture that is gone: %v", i, err)
			}
		}
	}
}
