// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/logx"
)

func TestImportDeniedExitHelper(t *testing.T) {
	if os.Getenv("MODAVD_TEST_DENIED_EXIT") == "1" {
		os.Exit(1)
	}
}

func importPermissionFailure(t *testing.T) error {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestImportDeniedExitHelper$")
	cmd.Env = append(os.Environ(), "MODAVD_TEST_DENIED_EXIT=1")
	err := cmd.Run()
	if err == nil {
		t.Fatal("expected command exit 1")
	}
	return fmt.Errorf("adb shell: %w (find: Permission denied)", err)
}

// ModAVD/ModAVD#646 changed the shared probes, not the local import policy.
// Match each real command shape and respond in its own wire format, so these
// local-policy tests fail rather than accepting an unexpected third command.
func fixtureResourceListing(t *testing.T, script string, dirs, files []string) string {
	t.Helper()
	const find = "find . -mindepth 1 -maxdepth 1"
	var out strings.Builder
	switch {
	case strings.Contains(script, find+" \\( -type d -printf 'd%f\\0' -o -type f -printf 'f%f\\0' \\)"):
		for _, name := range dirs {
			out.WriteString("d" + name + "\x00")
		}
		for _, name := range files {
			out.WriteString("f" + name + "\x00")
		}
	case strings.Contains(script, find+" -type d -print0 && printf '\\0' && "+find+" -type f -print0"):
		for _, name := range dirs {
			out.WriteString("./" + name + "\x00")
		}
		out.WriteByte(0)
		for _, name := range files {
			out.WriteString("./" + name + "\x00")
		}
	default:
		t.Fatalf("unexpected resource listing command: %q", script)
	}
	return out.String()
}

func fixtureResourceSize(script, full string) (lineEnding string, ok bool) {
	find := "find " + importQuote(full)
	switch {
	case strings.Contains(script, find+" -type f -printf '%s\\n' | awk "):
		return "", true // awk prints one sum without a line ending.
	case strings.Contains(script, find+" -type f -print0 |"):
		return "\n", true // stat prints one line per file; the fixture has one.
	default:
		return "", false
	}
}

func TestInstanceResourcesSkipOnlyDeniedDirectories(t *testing.T) {
	denied := importPermissionFailure(t)
	root := "/sdcard/Android/data/example.game"
	g := &scriptedGuest{reply: func(script string) (string, error) {
		switch {
		case strings.Contains(script, "-maxdepth 1"):
			return fixtureResourceListing(t, script, []string{"files", "noaccess"}, []string{"good"}), nil
		case strings.Contains(script, "-executable") && strings.Contains(script, "'./files'"):
			return "./files/locked[1]\x00", nil
		case strings.Contains(script, "-executable") && strings.Contains(script, "'./noaccess'"):
			return "./noaccess\x00", nil
		case strings.Contains(script, "-path"):
			if !strings.Contains(script, "'./files/locked\\[1]' -prune -o") &&
				!strings.Contains(script, "'./files/locked\\[1]' \\) -prune -o") {
				t.Errorf("literal path exclusion missing in %s", script)
			}
			if strings.Contains(script, "! -readable") {
				return "2\t./files/unreadable\x00", nil
			}
			return "9", nil
		}
		if _, ok := fixtureResourceSize(script, root+"/files"); ok {
			return "", denied
		}
		if _, ok := fixtureResourceSize(script, root+"/noaccess"); ok {
			return "", denied
		}
		if end, ok := fixtureResourceSize(script, root+"/good"); ok {
			return "11" + end, nil
		}
		if strings.Contains(script, "find "+importQuote(root+"/good")+` -type f | { while IFS= read -r p; do [ -r "$p" ]`) {
			return "", nil
		}
		t.Fatalf("unexpected shell: %q", script)
		return "", nil
	}}
	got, skipped, err := planResources(context.Background(), g.device(), root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"data/example.game/noaccess"}; !reflect.DeepEqual(skipped, want) {
		t.Fatalf("skipped = %q, want %q", skipped, want)
	}
	if len(got) != 2 || got[0].Path != root+"/files" || got[0].Size != 7 ||
		got[0].Unreadable != 1 || got[0].UnreadableBytes != 2 ||
		!reflect.DeepEqual(got[0].SkippedDirs, []string{"data/example.game/files/locked[1]"}) ||
		!reflect.DeepEqual(got[0].Excluded, []string{"./files/locked[1]", "./files/unreadable"}) ||
		got[1].Path != root+"/good" || got[1].Size != 11 {
		t.Fatalf("resources = %+v", got)
	}
	preview := (instanceGamePlan{Resources: got, SkippedWholeDirs: skipped}).plannedSkippedDirs()
	if want := []string{"data/example.game/files/locked[1]", "data/example.game/noaccess"}; !reflect.DeepEqual(preview, want) {
		t.Fatalf("preview skips = %q, want %q", preview, want)
	}
	read := importResourceArchive(root, "files", got[0].Excluded)
	for _, needle := range []string{"set -o pipefail;", "'./files/locked\\[1]'", "'./files/unreadable'", "-prune -o -print0 | tar -cf - --no-recursion --null -T -"} {
		if !strings.Contains(read, needle) {
			t.Errorf("read missing %q: %s", needle, read)
		}
	}
	if strings.Contains(read, "|| [ $? = 1 ]") {
		t.Fatalf("new read errors must not be treated as skips: %s", read)
	}
}

func TestInstanceResourceUnknownErrorsStillFail(t *testing.T) {
	denied := importPermissionFailure(t)
	offline := errors.New("adb: device offline")
	root := "/sdcard/Android/data/example.game"
	for _, tc := range []struct {
		name           string
		stepErr        error
		probe, probeRc string
		want           error
	}{
		{name: "transport", stepErr: offline, probeRc: "unexpected", want: offline},
		{name: "no denied directory", stepErr: denied, want: denied},
		{name: "read probe failed", stepErr: denied, probeRc: "offline", want: offline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &scriptedGuest{reply: func(script string) (string, error) {
				switch {
				case strings.Contains(script, "-maxdepth 1"):
					return fixtureResourceListing(t, script, []string{"files"}, nil), nil
				case strings.Contains(script, "-executable"):
					if tc.probeRc == "unexpected" {
						t.Fatal("transport errors must not trigger a denial probe")
					}
					if tc.probeRc == "offline" {
						return "", offline
					}
					return tc.probe, nil
				}
				if _, ok := fixtureResourceSize(script, root+"/files"); ok {
					return "", tc.stepErr
				}
				t.Fatalf("unexpected shell: %q", script)
				return "", nil
			}}
			res, skipped, err := planResources(context.Background(), g.device(), root)
			if res != nil || skipped != nil || !errors.Is(err, tc.want) {
				t.Fatalf("plan = %+v, skipped = %q, err = %v; want %v", res, skipped, err, tc.want)
			}
		})
	}
}

// A new source read failure must not publish a staged archive even when the
// already-readable bytes happen to equal the plan.
func TestRestrictedResourceTransferDoesNotPublishOnSourceError(t *testing.T) {
	src, dst, _ := importInstanceGuests(t)
	prior := importStreamFunc
	t.Cleanup(func() { importStreamFunc = prior })
	readErr := errors.New("new source read error")
	called := false
	importStreamFunc = func(_ context.Context, _, _ importDevice, read, _ string, _ func(io.Writer, io.Reader) error) error {
		called = true
		if !strings.Contains(read, " -prune -o -print0 | tar -cf - --no-recursion --null -T -") || strings.Contains(read, "|| [ $? = 1 ]") {
			t.Fatalf("bad archive selection: %s", read)
		}
		return readErr
	}
	res := "/sdcard/Android/data/example.game/files"
	d := dst.device().as(suIdentity{uid: 10123, groups: []int{9997}})
	err := copyResourceSelected(context.Background(), src.device(), d, res, 0, 0, "", true, &importProgress{}, []string{"./files/blocked"})
	if !called || !errors.Is(err, readErr) || dst.ran("publish()") {
		t.Fatalf("called=%t, err=%v, dst commands=%q", called, err, dst.scripts)
	}
}

func TestImportInstanceResultKeepsCompletedDirectorySkips(t *testing.T) {
	const (
		data = "/sdcard/Android/data/example.game/files"
		obb  = "/sdcard/Android/obb/example.game/pack"

		whole = "data/example.game/all-denied"
		first = "data/example.game/files/denied-data"
		later = "obb/example.game/pack/denied-obb"
	)
	for _, tc := range []struct {
		name, errorText string
		canceled        bool
		failedBefore    bool
	}{
		{name: "complete"},
		{name: "later item fails", errorText: "target write failed"},
		{name: "later item canceled", errorText: "已取消", canceled: true},
		{name: "resource preparation fails", errorText: "target identity not available", failedBefore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, dst, apk := importInstanceGuests(t)
			var warnings, diagnostics []string
			dst.m = &Service{Log: logx.New(func(level logx.Level, msg string) {
				if level == logx.Warn {
					warnings = append(warnings, msg)
				} else if level == logx.Info {
					diagnostics = append(diagnostics, msg)
				}
			})}
			if tc.failedBefore {
				reply := dst.reply
				dst.reply = func(script string) (string, error) {
					if strings.Contains(script, "pm list packages -U") {
						return "", errors.New(tc.errorText)
					}
					return reply(script)
				}
			}
			plan := instanceGamePlan{
				Package: "example.game", APKs: []string{apk}, APKBytes: 100, ResourceBytes: 12,
				SkippedWholeDirs: []string{whole},
				Resources: []instanceResource{
					{Path: data, Size: 7, Excluded: []string{"./files/denied-data"}, SkippedDirs: []string{first}},
					{Path: obb, Size: 5, Excluded: []string{"./pack/denied-obb"}, SkippedDirs: []string{later}},
				},
			}
			original := importStreamFunc
			t.Cleanup(func() { importStreamFunc = original })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			importStreamFunc = func(_ context.Context, _, _ importDevice, read, write string, copyData func(io.Writer, io.Reader) error) error {
				if strings.HasPrefix(write, "cat > ") {
					return copyData(io.Discard, bytes.NewReader(make([]byte, 100)))
				}
				entry, size := "files", 7
				if strings.Contains(read, "'./pack'") {
					entry, size = "pack", 5
					if tc.canceled {
						cancel()
						return ctx.Err()
					}
					if tc.errorText != "" {
						return errors.New(tc.errorText)
					}
				}
				if !strings.Contains(read, "tar -cf - --no-recursion --null -T -") {
					t.Fatalf("expected restricted transfer, got %s", read)
				}
				var buf bytes.Buffer
				tw := tar.NewWriter(&buf)
				if err := tw.WriteHeader(&tar.Header{Name: entry, Typeflag: tar.TypeDir, Mode: 0770}); err != nil {
					t.Fatal(err)
				}
				if err := tw.WriteHeader(&tar.Header{Name: entry + "/keep.bin", Size: int64(size), Mode: 0660}); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write(make([]byte, size)); err != nil {
					t.Fatal(err)
				}
				if err := tw.Close(); err != nil {
					t.Fatal(err)
				}
				return copyData(io.Discard, &buf)
			}

			results := dst.m.importInstanceEach(ctx, src.device(), dst.device(), []instanceGamePlan{plan}, nil)
			if len(results) != 1 {
				t.Fatalf("results = %+v", results)
			}
			got := results[0]
			if tc.failedBefore {
				if len(got.SkippedDirs) != 0 || len(warnings) != 0 || strings.Contains(got.Error, tc.errorText) || !strings.Contains(got.Error, "没能识别原因") || !strings.Contains(strings.Join(diagnostics, "\n"), tc.errorText) {
					t.Fatalf("reported a skipped directory before starting resources: result=%+v warnings=%q", got, warnings)
				}
				return
			}
			dirs, done := []string{whole, first}, []string{data}
			if tc.errorText == "" {
				dirs, done = append(dirs, later), append(done, obb)
				if got.Error != "" || got.Incomplete || len(got.ResourcesLeft) != 0 {
					t.Fatalf("unexpected failure: %+v", got)
				}
			} else if (tc.canceled && !strings.Contains(got.Error, tc.errorText)) || (!tc.canceled && (strings.Contains(got.Error, tc.errorText) || !strings.Contains(got.Error, "没能识别原因") || !strings.Contains(strings.Join(diagnostics, "\n"), tc.errorText))) || !got.Incomplete ||
				!reflect.DeepEqual(got.ResourcesLeft, []string{obb}) {
				t.Fatalf("lost the later error or remaining resource: %+v", got)
			}
			if !reflect.DeepEqual(got.SkippedDirs, dirs) || !reflect.DeepEqual(got.ResourcesDone, done) {
				t.Fatalf("skipped/done = %q/%q, want %q/%q", got.SkippedDirs, got.ResourcesDone, dirs, done)
			}
			wantWarning := fmt.Sprintf("game import: example.game skipped %d denied source resource directories", len(dirs))
			if !reflect.DeepEqual(warnings, []string{wantWarning}) {
				t.Fatalf("warnings = %q, want one summary %q", warnings, wantWarning)
			}
		})
	}
}
