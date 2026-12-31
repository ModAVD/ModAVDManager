// SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"modavd/internal/gamesource"
)

func offlineFixture(t *testing.T) *offlineSource {
	t.Helper()
	data := fstest.MapFS{
		"system/packages.xml": {Data: []byte(`<packages>
 <package name="android" codePath="/system/framework/framework-res.apk" publicFlags="1"/>
 <package name="other.user" codePath="/data/app/missing"/>
 <package name="example.game" codePath="/data/app/~~hash/example-1" publicFlags="0"/>
 </packages>`)},
		"system/users/0/package-restrictions.xml": {Data: []byte(`<package-restrictions><pkg name="other.user" inst="false"/></package-restrictions>`)},
		"app/~~hash/example-1/base.apk":           {Data: []byte("base")},
		"app/~~hash/example-1/split.arm.apk":      {Data: []byte("split")},
		"app/~~hash/example-1/lib/foo.so":         {Data: []byte("lib")},
		"data/example.game/settings":              {Data: []byte("private")},
	}
	public := fstest.MapFS{
		"data/example.game/files/a/file.bin": {Data: []byte("abc")},
		"data/example.game/files/link":       {Mode: fs.ModeSymlink, Data: []byte("/data")},
		"data/example.game/cache/log":        {Data: []byte("ignored")},
		"obb/example.game/main.obb":          {Data: []byte("obb")},
		"obb/example.game/log":               {Data: []byte("ignored")},
	}
	o := &offlineSource{data: data, public: public, apps: map[string][]string{}}
	if err := o.index(); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestOfflineSourceBrowseEstimateAndCopy(t *testing.T) {
	resetSizeCache(t)
	ctx := t.Context()
	offline := offlineFixture(t)
	m := &Service{}
	src := gamesource.Source{Kind: "mumu", Index: 1, Install: "fixture"}
	closed := 0
	setTestVar(t, &tryOffline, func(context.Context, gamesource.Source) (importDevice, error) {
		return importDevice{offline: offline, release: func() { closed++ }}, nil
	})
	setTestVar(t, &acquirePlayer, func(context.Context, gamesource.Source, bool, func(uint32) time.Time) (gamesource.Player, func(), error) {
		t.Fatal("unexpected vendor launch")
		return gamesource.Player{}, nil, nil
	})
	setTestVar(t, &listExternalSources, func(context.Context) ([]gamesource.Player, error) { return []gamesource.Player{{Source: src}}, nil })
	apps, err := m.BrowseSourceApps(ctx, src, 0)
	if err != nil || len(apps) != 1 || apps[0].Package != "example.game" {
		t.Fatalf("apps=%v err=%v", apps, err)
	}
	entries, err := m.SourceFiles(ctx, src, "example.game", "", 0)
	if err != nil || !slices.Equal(entries, []ResourceEntry{{"cache", true}, {"files", true}}) {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	games := []ImportEstimateGame{{ImportApp: apps[0], Data: []string{"files"}}}
	est, err := m.estimateExternal(ctx, src, games)
	if err != nil || est.Bytes != 15 || closed != 3 {
		t.Fatalf("estimate=%v closed=%d err=%v", est, closed, err)
	}
	d, err := m.gameSource(ctx, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.disconnect()
	apks, err := sourceAPKs(ctx, d, "example.game")
	if err != nil || len(apks) != 2 {
		t.Fatalf("apks=%v err=%v", apks, err)
	}
	var b bytes.Buffer
	for _, name := range apks {
		if err := d.offline.copyAPK(&b, name); err != nil {
			t.Fatal(err)
		}
	}
	if b.String() != "basesplit" {
		t.Fatal(b.String())
	}
	b.Reset()
	p := &importProgress{}
	n, err := d.offline.resources(ctx, "/sdcard/Android/data/example.game/files", &b, p)
	if err != nil || n != 3 || p.done != 3 || p.skipped != 1 {
		t.Fatalf("transfer %d %+v %v", n, p, err)
	}
	r := tar.NewReader(&b)
	var files []string
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		body, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, h.Name+"="+string(body))
	}
	if !slices.Equal(files, []string{"files/a/file.bin=abc"}) {
		t.Fatal(files)
	}
	if _, err := m.SourceFiles(ctx, src, "example.game", "../other", 0); err == nil {
		t.Fatal("escaped package")
	}
}

func TestOfflineFallbackOnlyOnExplicitSelection(t *testing.T) {
	m := &Service{}
	src := gamesource.Source{Kind: "ldplayer"}
	setTestVar(t, &tryOffline, func(context.Context, gamesource.Source) (importDevice, error) {
		return importDevice{}, errors.ErrUnsupported
	})
	fallback := errors.New("vendor launcher")
	calls := 0
	setTestVar(t, &acquirePlayer, func(_ context.Context, s gamesource.Source, start bool, _ func(uint32) time.Time) (gamesource.Player, func(), error) {
		if s != src || !start {
			t.Fatal("wrong fallback")
		}
		calls++
		return gamesource.Player{}, nil, fallback
	})
	if _, err := m.gameSource(t.Context(), src, 0); !errors.Is(err, fallback) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.gameSource(ctx, src, 0); err == nil || calls != 1 {
		t.Fatalf("canceled request tried to start: %v %d", err, calls)
	}
}

func TestAndroidBinarySettings(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("ABX\x00\x10")
	intern := func(s string) {
		b.Write([]byte{255, 255})
		binary.Write(&b, binary.BigEndian, uint16(len(s)))
		b.WriteString(s)
	}
	b.WriteByte(0x32)
	intern("package-restrictions")
	b.WriteByte(0x32)
	intern("pkg")
	b.WriteByte(0x3f)
	intern("name")
	intern("example.game")
	b.WriteByte(0xdf)
	intern("inst")
	b.Write([]byte{0x33, 0, 1, 0x33, 0, 0, 0x11})
	data := b.Bytes()
	for n := 0; n <= len(data); n++ {
		var got attributes
		err := readSettings(fstest.MapFS{"xml": {Data: data[:n]}}, "xml", "package-restrictions", "pkg", func(a attributes) error { got = a; return nil })
		if n < len(data) && err == nil {
			t.Fatalf("truncated at %d", n)
		}
		if n == len(data) && (err != nil || got["name"] != "example.game" || got["inst"] != "false") {
			t.Fatalf("%v %v", got, err)
		}
	}
}

func TestOfflineFallsBackToStartedPlayerAndReleasesLastConnection(t *testing.T) {
	m := &Service{Root: managerTestRoot(t, 1)}
	source := gamesource.Source{Kind: "ldplayer", Index: 3}
	setTestVar(t, &tryOffline, func(context.Context, gamesource.Source) (importDevice, error) {
		return importDevice{}, errors.ErrUnsupported
	})
	var starts, released, drop int
	setTestVar(t, &acquirePlayer, func(_ context.Context, s gamesource.Source, start bool, _ func(uint32) time.Time) (gamesource.Player, func(), error) {
		if s != source || !start {
			t.Fatal("wrong fallback")
		}
		starts++
		return gamesource.Player{Source: s, Port: 58526, Ready: true}, func() { released++ }, nil
	})
	setTestVar(t, &connectADBSource, func(m *Service, _ context.Context, port int) (importDevice, error) {
		if port != 58526 {
			t.Fatal(port)
		}
		return importDevice{m: m, serial: "127.0.0.1:58526", fresh: starts == 1, exec: func(_ context.Context, args ...string) (string, error) {
			if args[0] == "disconnect" {
				drop++
				return "", nil
			}
			if strings.Contains(args[len(args)-1], "pm path --user 0 android") {
				return "1\npackage:/system/android.apk", nil
			}
			return "package:example.game", nil
		}}, nil
	})
	d, err := m.gameSource(t.Context(), source, 0)
	if err != nil {
		t.Fatal(err)
	}
	packages, err := m.SourcePackages(t.Context(), source)
	if err != nil || !slices.Equal(packages, []string{"example.game"}) || released != 1 || drop != 0 {
		t.Fatal(packages, err, released, drop)
	}
	d.disconnect()
	if released != 2 || drop != 1 {
		t.Fatal(released, drop)
	}
}

func TestLDSharedOBB(t *testing.T) {
	src := offlineFixture(t)
	src.shared = fstest.MapFS{"obb/example.game/main.obb": {Data: []byte("shared")}}
	d := importDevice{offline: src}
	game := ImportGame{Package: "example.game"}
	if _, err := resourcePaths(t.Context(), d, game); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("ambiguous OBB: %v", err)
	}
	src.public = fstest.MapFS{"obb/example.game": {Mode: fs.ModeDir}}
	if _, err := resourcePaths(t.Context(), d, game); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("empty directory masking shared OBB: %v", err)
	}
	src.public = fstest.MapFS{}
	want := "shared"
	files, err := resourcePaths(t.Context(), d, game)
	if err != nil || !slices.Equal(files, []string{"/sdcard/Android/obb/example.game/main.obb"}) {
		t.Fatal(files, err)
	}
	n, err := importSize(t.Context(), d, files)
	if err != nil || n != int64(len(want)) {
		t.Fatal(n, err)
	}
	var b bytes.Buffer
	if _, err := src.resources(t.Context(), files[0], &b, &importProgress{}); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(&b)
	if _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(r); err != nil || string(body) != want {
		t.Fatal(string(body), err)
	}
}

func TestOfflinePreflightReleasesDiskAndRechecksADB(t *testing.T) {
	m := &Service{Root: managerTestRoot(t, 1)}
	source := gamesource.Source{Kind: "ldplayer", Index: 2}
	ctx := t.Context()
	o := offlineFixture(t)
	o.shared = fstest.MapFS{"obb/example.game/patch.obb": {Data: []byte("shared")}}
	var locked bool
	starts, releases, checks := 0, 0, 0
	setTestVar(t, &tryOffline, func(context.Context, gamesource.Source) (importDevice, error) {
		locked = true
		return importDevice{offline: o, release: func() {
			if !locked {
				t.Fatal("released twice")
			}
			locked = false
		}}, nil
	})
	setTestVar(t, &acquirePlayer, func(_ context.Context, _ gamesource.Source, start bool, _ func(uint32) time.Time) (gamesource.Player, func(), error) {
		if locked || !start {
			t.Fatal("started before releasing disks")
		}
		starts++
		return gamesource.Player{Source: source, Port: 58526, Ready: true}, func() { releases++ }, nil
	})
	setTestVar(t, &connectADBSource, func(m *Service, _ context.Context, _ int) (importDevice, error) {
		return importDevice{m: m, exec: func(_ context.Context, args ...string) (string, error) {
			s := args[len(args)-1]
			switch {
			case strings.Contains(s, "pm path --user 0 android"):
				return "1\npackage:/system/android.apk", nil
			case strings.Contains(s, "pm list packages -3"):
				checks++
				return "package:example.game", nil
			case strings.Contains(s, "find . -mindepth"):
				return "\x00./main.obb\x00./patch.OBB\x00./ignore.txt\x00", nil
			}
			t.Fatalf("unexpected command %q", s)
			return "", nil
		}}, nil
	})
	game := ImportGame{Package: "example.game"}
	read := func(d importDevice) ([]string, error) {
		if _, err := packageList(ctx, d, "-3"); err != nil {
			return nil, err
		}
		return resourcePaths(ctx, d, game)
	}
	game.Data = []string{"../private"}
	if _, _, err := prepareSource(ctx, m, source, 0, read); err == nil || starts != 0 || locked {
		t.Fatalf("invalid selection: %v", err)
	}
	game.Data = nil
	d, files, err := prepareSource(ctx, m, source, 0, read)
	if err != nil {
		t.Fatal(err)
	}
	d.disconnect()
	if starts != 1 || checks != 1 || releases != 1 || locked || !slices.Equal(files, []string{"/sdcard/Android/obb/example.game/main.obb", "/sdcard/Android/obb/example.game/patch.OBB"}) {
		t.Fatalf("starts=%d checks=%d releases=%d files=%v", starts, checks, releases, files)
	}
}
