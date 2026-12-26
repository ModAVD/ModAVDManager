// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

func TestDirectADBImportFlow(t *testing.T) {
	src, dst := flowGuests(t, false)
	m := src.m
	boot := "first"
	const port = 58526
	const serial = "127.0.0.1:58526"
	setTestVar(t, &listExternalSources, func(context.Context) ([]gamesource.Player, error) {
		t.Fatal("a direct connection looked for vendor installations")
		return nil, nil
	})
	prev := src.reply
	src.reply = func(script string) (string, error) {
		switch {
		case strings.Contains(script, "getprop sys.boot_completed"):
			return "1\npackage:/system/framework/framework-res.apk\n", nil
		case strings.Contains(script, "while IFS= read -r p; do [ -r"):
			return "20\t/sdcard/Android/data/example.game/files/assets/unreadable\n", nil
		case strings.Contains(script, "pm list packages -3"):
			return "package:example.game\n", nil
		case strings.Contains(script, "cd /sdcard/Android && if [ -d 'data/example.game'"):
			return "./files\x00\x00", nil
		}
		return prev(script)
	}
	setTestVar(t, &connectADBSource, func(_ *Service, _ context.Context, p int) (importDevice, error) {
		if p != port {
			t.Fatalf("unexpected connection to %d", p)
		}
		d := src.device()
		d.serial, d.bootID = serial, boot
		return d, nil
	})
	ctx := t.Context()
	for _, p := range []int{-1, 0, 65536, 5037, m.Root.ScriptAdbServerPort(), m.Root.AdbServerPort(), m.Root.Ports().Adb(1)} {
		if _, err := m.ADBSource(ctx, p); err == nil {
			t.Fatalf("port %d was accepted", p)
		}
	}
	p, err := m.ADBSource(ctx, port)
	if err != nil || !p.DirectADB() || p.Name != serial {
		t.Fatalf("probe: %+v %v", p, err)
	}
	apps, err := m.BrowseSourceApps(ctx, p.Source, 1)
	if err != nil || len(apps) != 1 || apps[0].Package != "example.game" {
		t.Fatalf("apps: %+v %v", apps, err)
	}
	g := ImportGame{Package: "example.game", Data: []string{"files/assets"}}
	files, err := m.SourceFiles(ctx, p.Source, g.Package, "", 1)
	if err != nil || len(files) != 1 || files[0].Name != "files" || !files[0].Directory {
		t.Fatalf("files: %+v %v", files, err)
	}
	estimate, err := m.EstimateImportGames(ctx, 1, p.Source, []ImportEstimateGame{{ImportApp: ImportApp{Package: g.Package}, Data: g.Data}})
	if err != nil || estimate.Bytes != 280 {
		t.Fatalf("estimate = %+v %v", estimate, err)
	}
	fakeStream(t, func(read, write string) int {
		if strings.HasPrefix(write, "cat > ") {
			return 100
		}
		return 180
	})
	d, err := m.gameSource(ctx, p.Source, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.disconnect()
	result, err := importGame(ctx, d, dst.device(), g, nil)
	if err != nil || result.APKBytes != 100 || result.ResourceBytes != 180 || result.SkippedFiles != 1 {
		t.Fatalf("transfer: %+v %v", result, err)
	}
	if _, err := m.EstimateImportGames(ctx, 1, p.Source, []ImportEstimateGame{{ImportApp: ImportApp{Package: "system.app"}}}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("unlisted package: %v", err)
	}
	boot = "second"
	if _, err := m.gameSource(ctx, p.Source, 1); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("reused port: %v", err)
	}
}

func TestDirectADBGameChecks(t *testing.T) {
	for _, fail := range []string{"", "pm path", "command -v", "split_config.apk", "'obb'", "'data'"} {
		t.Run(fail, func(t *testing.T) {
			g := &scriptedGuest{reply: func(s string) (string, error) {
				if fail != "" && strings.Contains(s, fail) {
					return "", errors.New("permission denied")
				}
				if strings.HasPrefix(s, "pm path") {
					return "package:/custom/base.apk\npackage:/custom/split_config.apk", nil
				}
				return "", nil
			}}
			d := g.device()
			d.direct = true
			_, err := sourceAPKs(t.Context(), d, "a.game")
			if err == nil {
				_, err = listResourceDir(t.Context(), d, "obb/a.game", "")
			}
			if err == nil {
				_, err = listResourceDir(t.Context(), d, "data/a.game", "")
			}
			if (err == nil) != (fail == "") {
				t.Fatalf("probe %q: %v", fail, err)
			}
		})
	}
}

func TestDirectADBSharedTransport(t *testing.T) {
	m := &Service{Root: managerTestRoot(t)}
	const port = 58526
	const serial = "127.0.0.1:58526"
	connects, drops := 0, 0
	setTestVar(t, &connectADBSource, func(_ *Service, _ context.Context, _ int) (importDevice, error) {
		connects++
		return importDevice{bootID: "first", serial: serial, fresh: connects == 1, exec: func(_ context.Context, args ...string) (string, error) {
			switch args[0] {
			case "disconnect":
				if args[1] != serial {
					t.Fatal(args)
				}
				drops++
			case "shell":
				return "1\npackage:/system/framework/framework-res.apk", nil
			}
			return "", nil
		}}, nil
	})
	ctx := t.Context()
	first, err := m.directDevice(ctx, port, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.directDevice(ctx, port, "")
	if err != nil {
		t.Fatal(err)
	}
	first.disconnect()
	if drops != 0 {
		t.Fatal("disconnected during another request")
	}
	second.disconnect()
	if drops != 1 {
		t.Fatalf("new transport disconnected %d times", drops)
	}
	if _, err := m.ADBSource(ctx, port); err != nil || drops != 1 {
		t.Fatalf("existing transport: drops=%d err=%v", drops, err)
	}
}

// The first connection to a device that has not allowed this computer yet is refused, but the server keeps the
// transport for the prompt. Once the user has accepted, adb says it is there already: it is still ours to drop.
func TestDirectADBDropsTransportAfterPrompt(t *testing.T) {
	m := &Service{Root: managerTestRoot(t)}
	const serial = "127.0.0.1:58526"
	drops := make(chan string, 4)
	allowed := false
	connects := 0
	setTestVar(t, &connectADBSource, func(m *Service, _ context.Context, _ int) (importDevice, error) {
		connects++
		d := importDevice{m: m, serial: serial, exec: func(_ context.Context, args ...string) (string, error) {
			if args[0] == "disconnect" {
				drops <- args[1]
				return "", nil
			}
			return "1\npackage:/system/framework/framework-res.apk", nil
		}}
		if !allowed {
			d.unauthorized = connects == 1
			return d, errors.New("device unauthorized")
		}
		d.bootID = "first"
		return d, nil
	})
	for range 2 { // the second try finds the transport of the first one, still without permission
		if _, err := m.ADBSource(t.Context(), 58526); errs.CodeOf(err) != errs.NotReady || len(drops) != 0 {
			t.Fatalf("waiting for the prompt: drops=%d err=%v", len(drops), err)
		}
	}
	allowed = true
	if _, err := m.ADBSource(t.Context(), 58526); err != nil || len(drops) != 1 {
		t.Fatalf("accepted: drops=%d err=%v", len(drops), err)
	}
	if got := <-drops; got != serial {
		t.Fatalf("dropped %q", got)
	}
	if _, err := m.ADBSource(t.Context(), 58526); err != nil || len(drops) != 0 {
		t.Fatalf("a connection of somebody else: drops=%d err=%v", len(drops), err)
	}

	// Nobody answers the prompt: the transport does not stay for good.
	setTestVar(t, &adbPromptWait, 10*time.Millisecond)
	allowed, connects = false, 0
	if _, err := m.ADBSource(t.Context(), 58526); err == nil {
		t.Fatal("connected without permission")
	}
	select {
	case got := <-drops:
		if got != serial {
			t.Fatalf("dropped %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the unanswered transport stayed")
	}
}

func TestConnectUnauthorized(t *testing.T) {
	for reply, want := range map[string]bool{
		"failed to authenticate to 127.0.0.1:58526\r\n": true, "connected to 127.0.0.1:58526": false,
		"already connected to 127.0.0.1:58526": false, "failed to connect to 127.0.0.1:58526": false,
	} {
		if got := connectUnauthorized(reply); got != want || got && connectIsNew(reply) {
			t.Errorf("%q: %t", reply, got)
		}
	}
}

func TestDirectADBBrowseReleasesTransport(t *testing.T) {
	m := &Service{Root: managerTestRoot(t)}
	const serial = "127.0.0.1:58526"
	drops := 0
	setTestVar(t, &connectADBSource, func(_ *Service, _ context.Context, _ int) (importDevice, error) {
		return importDevice{bootID: "first", serial: serial, fresh: true, exec: func(_ context.Context, args ...string) (string, error) {
			if args[0] == "disconnect" {
				drops++
				return "", nil
			}
			if strings.Contains(args[len(args)-1], "getprop sys.boot_completed") {
				return "1\npackage:/system/framework/framework-res.apk", nil
			}
			return "", nil
		}}, nil
	})
	ctx := t.Context()
	s := gamesource.Source{Kind: "adb", Index: 58526, Install: adbSourceID(58526, "first")}
	if _, err := m.BrowseSourceApps(ctx, s, 1); err != nil || drops != 1 {
		t.Fatalf("apps: drops=%d err=%v", drops, err)
	}
	if _, err := m.SourcePackages(ctx, s); err != nil || drops != 2 {
		t.Fatalf("packages: drops=%d err=%v", drops, err)
	}
	if _, err := m.SourceFiles(ctx, s, "missing.app", "", 1); err == nil || drops != 3 {
		t.Fatalf("missing app: drops=%d err=%v", drops, err)
	}
}

func TestDirectADBMeasureRejectsIncompatibleSource(t *testing.T) {
	for _, failure := range []string{"command -v", "'data'", "'obb'", "missing base"} {
		t.Run(failure, func(t *testing.T) {
			src, _ := flowGuests(t, false)
			prev := src.reply
			src.reply = func(s string) (string, error) {
				if failure == "missing base" && strings.Contains(s, "pm path") {
					return "package:/app/a.apk\npackage:/app/b.apk", nil
				}
				if strings.Contains(s, failure) {
					return "", errors.New("unavailable")
				}
				return prev(s)
			}
			d := src.device()
			d.direct = true
			game := ImportGame{Package: "example.game", Data: []string{"files"}}
			if _, err := src.m.measureGames(t.Context(), d, gamesource.Source{Kind: "adb"}, []ImportGame{game}); err == nil {
				t.Fatal("preflight accepted incompatible source")
			}
		})
	}
}

func TestDirectADBRefusesUnavailableDevice(t *testing.T) {
	m := &Service{Root: managerTestRoot(t)}
	for _, failure := range []string{"unauthorized", "booting", "no package manager"} {
		t.Run(failure, func(t *testing.T) {
			setTestVar(t, &connectADBSource, func(_ *Service, _ context.Context, _ int) (importDevice, error) {
				if failure == "unauthorized" {
					return importDevice{}, errors.New("device unauthorized")
				}
				return importDevice{bootID: "first", exec: func(context.Context, ...string) (string, error) {
					if failure == "booting" {
						return "0\npackage:/system/framework/framework-res.apk", nil
					}
					return "1\n", nil
				}}, nil
			})
			if _, err := m.ADBSource(t.Context(), 58526); errs.CodeOf(err) != errs.NotReady {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}
