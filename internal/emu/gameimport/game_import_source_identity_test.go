// SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

// unwrapSu undoes importDevice.script's su wrapper: it returns the command the app UID runs and whether there was one.
func unwrapSu(script string) (string, bool) {
	i := strings.Index(script, "exec su ")
	if i < 0 {
		return script, false
	}
	_, quoted, ok := strings.Cut(script[i:], " sh -c ")
	if !ok || len(quoted) < 2 {
		return script, false
	}
	return strings.ReplaceAll(quoted[1:len(quoted)-1], `'"'"'`, "'"), true
}

// sourceGuest is a source whose game directory is 700 and owned by the app: only the app's UID can list or count it.
func sourceGuest(t *testing.T, uidReply func() (string, error), suWorks bool) *scriptedGuest {
	t.Helper()
	denied := importPermissionFailure(t)
	root := "/sdcard/Android/data/example.game"
	return &scriptedGuest{reply: func(script string) (string, error) {
		inner, app := unwrapSu(script)
		switch {
		case strings.Contains(inner, "pm list packages -U"):
			return uidReply()
		case strings.Contains(inner, "su --help"):
			return "", nil
		case inner == "cd /sdcard/Android && true":
			if !suWorks {
				return "", errors.New("su: not found")
			}
			return "", nil
		case strings.Contains(inner, "ps -A -o NAME"):
			return "NAME\ninit\nexit:0\n", nil
		}
		if !strings.Contains(inner, "/Android/") && !strings.Contains(inner, "-maxdepth 1") {
			t.Fatalf("unexpected shell: %q", script)
		}
		if !app {
			// The shell cannot enter the directory. The probe finds it, so planning can only skip it whole.
			if strings.Contains(inner, "-executable") {
				return "./example.game\x00", nil
			}
			return "", denied
		}
		switch {
		case strings.Contains(inner, "-maxdepth 1"):
			if strings.Contains(inner, "/obb/") {
				return fixtureResourceListing(t, inner, nil, nil), nil
			}
			return fixtureResourceListing(t, inner, []string{"HGDownload"}, []string{"flag"}), nil
		}
		if _, ok := fixtureResourceSize(inner, root+"/HGDownload"); ok {
			return "4096", nil
		}
		if _, ok := fixtureResourceSize(inner, root+"/flag"); ok {
			return "3", nil
		}
		if strings.Contains(inner, "-type f | { while") {
			return "", nil
		}
		t.Fatalf("unexpected app command: %q", inner)
		return "", nil
	}}
}

func TestPlanInstanceGameReadsAsSourceAppUID(t *testing.T) {
	src := sourceGuest(t, func() (string, error) { return "package:example.game uid:10456\n", nil }, true)
	src.reply = wrapApk(t, src.reply)
	plan, err := planInstanceGame(context.Background(), src.device(), "example.game", true)
	if err != nil {
		t.Fatal(err)
	}
	if plan.SourceIdentity.uid != 10456 {
		t.Fatalf("identity = %+v, want the source's own UID", plan.SourceIdentity)
	}
	if len(plan.Resources) != 2 || plan.ResourceBytes != 4099 || len(plan.plannedSkippedDirs()) != 0 || plan.SkippedFiles != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	if !src.ran("exec su 10456,10456,9997 sh -c") {
		t.Fatalf("the source was never read as the app: %q", src.scripts)
	}
}

func TestPlanInstanceGameFallsBackToShell(t *testing.T) {
	for _, tc := range []struct {
		name    string
		uid     func() (string, error)
		suWorks bool
	}{
		{"no app uid", func() (string, error) { return "", errors.New("pm failed") }, true},
		{"su unusable", func() (string, error) { return "package:example.game uid:10456\n", nil }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := sourceGuest(t, tc.uid, tc.suWorks)
			src.reply = wrapApk(t, src.reply)
			plan, err := planInstanceGame(context.Background(), src.device(), "example.game", true)
			if err != nil {
				t.Fatal(err)
			}
			if plan.SourceIdentity.set() {
				t.Fatalf("identity = %+v, want the shell", plan.SourceIdentity)
			}
			// Same result as before: the unreadable directory is skipped whole and reported.
			if want := []string{"data/example.game", "obb/example.game"}; !reflect.DeepEqual(plan.SkippedWholeDirs, want) || len(plan.Resources) != 0 {
				t.Fatalf("skipped = %q, resources = %+v", plan.SkippedWholeDirs, plan.Resources)
			}
		})
	}
}

// wrapApk adds the package manager answers planInstanceGame asks before it reads any resource.
func wrapApk(t *testing.T, next func(string) (string, error)) func(string) (string, error) {
	apk := "/data/app/~~x/example.game-1/base.apk"
	return func(script string) (string, error) {
		inner, app := unwrapSu(script)
		switch {
		case strings.Contains(inner, "pm path --user 0 example.game"), strings.Contains(inner, "find '"+apk+"'"):
			if app {
				t.Errorf("package command run as the app: %q", script)
			}
		}
		switch {
		case strings.Contains(inner, "pm path --user 0 example.game"):
			return "package:" + apk + "\n", nil
		case strings.Contains(inner, "find '"+apk+"'"):
			return "100", nil
		}
		return next(script)
	}
}

// The tar of a resource runs as the source's app UID from the plan; what checks that the game is stopped does not.
func TestImportInstanceGamePacksAsSourceAppUID(t *testing.T) {
	src, dst, apk := importInstanceGuests(t)
	prior := importStreamFunc
	t.Cleanup(func() { importStreamFunc = prior })
	var reads []importDevice
	importStreamFunc = func(_ context.Context, from, to importDevice, read, write string, copyData func(io.Writer, io.Reader) error) error {
		if strings.HasPrefix(write, "tar -xomf") {
			reads = append(reads, from)
			if to.identity.uid != 10123 {
				t.Fatalf("target unpacked as %+v, want its own UID", to.identity)
			}
		}
		n, name := 100, "x"
		if strings.HasPrefix(write, "cat > ") {
			return copyData(io.Discard, bytes.NewReader(make([]byte, n)))
		}
		name, _, _ = strings.Cut(read[strings.Index(read, "tar -cf - './")+len("tar -cf - './"):], "'")
		size := 150
		if strings.Contains(read, "/obb/") {
			size = 50
		}
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		_ = w.WriteHeader(&tar.Header{Name: name, Size: int64(size), Mode: 0660, Typeflag: tar.TypeReg})
		_, _ = w.Write(make([]byte, size))
		_ = w.Close()
		return copyData(io.Discard, &buf)
	}
	plan := instancePlan(apk)
	plan.SourceIdentity = suIdentity{uid: 10456, groups: []int{9997}}
	if _, err := importInstanceGame(context.Background(), src.device(), dst.device(), plan, nil); err != nil {
		t.Fatal(err)
	}
	// The check that the game is stopped looks at every process, which the app UID cannot.
	checked := false
	for _, s := range src.scripts {
		if strings.Contains(s, "ps -A -o NAME") {
			checked = true
			if strings.Contains(s, "su ") {
				t.Errorf("stopped-check ran with an identity: %q", s)
			}
		}
	}
	if !checked {
		t.Error("the source was never checked for a running game")
	}
	if len(reads) != 2 {
		t.Fatalf("resource transfers = %d", len(reads))
	}
	for _, from := range reads {
		if from.identity.uid != 10456 {
			t.Fatalf("source read as %+v, want the source's own UID", from.identity)
		}
	}
}

// Without a source identity the source is read as the shell, and the target is written as its own UID as before.
func TestImportInstanceGamePacksAsShellWithoutIdentity(t *testing.T) {
	src, dst, apk := importInstanceGuests(t)
	prior := importStreamFunc
	t.Cleanup(func() { importStreamFunc = prior })
	importStreamFunc = func(_ context.Context, from, _ importDevice, read, write string, copyData func(io.Writer, io.Reader) error) error {
		if from.identity.set() {
			t.Fatalf("source read as %+v without an identity", from.identity)
		}
		if strings.HasPrefix(write, "cat > ") {
			return copyData(io.Discard, bytes.NewReader(make([]byte, 100)))
		}
		name, _, _ := strings.Cut(read[strings.Index(read, "tar -cf - './")+len("tar -cf - './"):], "'")
		size := 150
		if strings.Contains(read, "/obb/") {
			size = 50
		}
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		_ = w.WriteHeader(&tar.Header{Name: name, Size: int64(size), Mode: 0660, Typeflag: tar.TypeReg})
		_, _ = w.Write(make([]byte, size))
		_ = w.Close()
		return copyData(io.Discard, &buf)
	}
	if _, err := importInstanceGame(context.Background(), src.device(), dst.device(), instancePlan(apk), nil); err != nil {
		t.Fatal(err)
	}
}

// The app UID is used, and a subdirectory is still denied to it: it is skipped and reported as in ModAVDManager#499.
func TestPlanInstanceGameSkipsWhatTheAppUIDCannotRead(t *testing.T) {
	denied := importPermissionFailure(t)
	root := "/sdcard/Android/data/example.game"
	src := &scriptedGuest{}
	src.reply = wrapApk(t, func(script string) (string, error) {
		inner, app := unwrapSu(script)
		switch {
		case strings.Contains(inner, "pm list packages -U"):
			return "package:example.game uid:10456\n", nil
		case strings.Contains(inner, "su --help"), inner == "cd /sdcard/Android && true":
			return "", nil
		case strings.Contains(inner, "-maxdepth 1"):
			if strings.Contains(inner, "/obb/") {
				return fixtureResourceListing(t, inner, nil, nil), nil
			}
			return fixtureResourceListing(t, inner, []string{"files"}, nil), nil
		case strings.Contains(inner, "-executable"):
			return "./files/locked\x00", nil
		case strings.Contains(inner, "-path"):
			if strings.Contains(inner, "! -readable") {
				return "", nil
			}
			return "9", nil
		}
		if _, ok := fixtureResourceSize(inner, root+"/files"); ok {
			return "", denied
		}
		t.Fatalf("unexpected command (app=%t): %q", app, inner)
		return "", nil
	})
	plan, err := planInstanceGame(context.Background(), src.device(), "example.game", true)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.SourceIdentity.set() || len(plan.Resources) != 1 || plan.Resources[0].Size != 9 {
		t.Fatalf("plan = %+v", plan)
	}
	if want := []string{"data/example.game/files/locked"}; !reflect.DeepEqual(plan.plannedSkippedDirs(), want) {
		t.Fatalf("skipped = %q, want %q", plan.plannedSkippedDirs(), want)
	}
}

// Opening the list reads as the shell and never uses su; picking the game then reads it as its own UID.
func TestListImportAppsDoesNotUseAppIdentityUntilPicked(t *testing.T) {
	inner := sourceGuest(t, func() (string, error) { return "package:example.game uid:10456\n", nil }, true)
	next := wrapApk(t, inner.reply)
	src := &scriptedGuest{}
	src.reply = func(script string) (string, error) {
		switch {
		case strings.Contains(script, "pm list packages -3"):
			return "package:example.game\n", nil
		case strings.Contains(script, "nonLocalizedLabel="):
			return "\x1eexample.game\x1fnonLocalizedLabel=Example\n", nil
		}
		return next(script)
	}
	apps, err := listImportApps(context.Background(), src.device())
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || !reflect.DeepEqual(apps[0].SkippedDirs, []string{"data/example.game", "obb/example.game"}) {
		t.Fatalf("apps = %+v, want the game shown as partial", apps)
	}
	if src.ran("exec su ") || src.ran("su --help") || src.ran("pm list packages -U") {
		t.Fatalf("the list used an app identity: %q", src.scripts)
	}
	plan, err := planInstanceGame(context.Background(), src.device(), "example.game", true)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.SourceIdentity.set() || len(plan.plannedSkippedDirs()) != 0 || plan.ResourceBytes != 4099 {
		t.Fatalf("plan after picking = %+v, want everything read as the app", plan)
	}
}

// The no-identity plan is what the list shows.
func TestPlanInstanceGameWithoutAppIdentityNeverUsesSu(t *testing.T) {
	src := sourceGuest(t, func() (string, error) { return "package:example.game uid:10456\n", nil }, true)
	src.reply = wrapApk(t, src.reply)
	plan, err := planInstanceGame(context.Background(), src.device(), "example.game", false)
	if err != nil {
		t.Fatal(err)
	}
	if plan.SourceIdentity.set() || src.ran("exec su ") || !reflect.DeepEqual(plan.SkippedWholeDirs, []string{"data/example.game", "obb/example.game"}) {
		t.Fatalf("plan = %+v, commands = %q", plan, src.scripts)
	}
}
