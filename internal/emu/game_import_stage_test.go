// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/logx"
)

// posixShell runs guest scripts with a real POSIX shell on this computer (the test is skipped without one). Git for
// Windows keeps its tools in ..\usr\bin; Windows' own find.exe and sort.exe must not be the ones that run.
func posixShell(t *testing.T) (string, func(script string) (string, error)) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	bin := filepath.Dir(sh)
	path := "PATH=" + bin + string(os.PathListSeparator) + filepath.Join(bin, "..", "usr", "bin") + string(os.PathListSeparator) + os.Getenv("PATH")
	run := func(script string) (string, error) {
		cmd := exec.Command(sh, "-c", script)
		cmd.Env = append(os.Environ(), path)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// The guest's mv (toybox) and GNU mv know -T; BSD mv (macOS) does not. There, -nT is played by a mv that
	// renames only when the target does not exist. Replacement is exercised only on regular files.
	shim := ""
	if _, err := run(`d=$(mktemp -d) && mkdir "$d/a" && mv -nT "$d/a" "$d/b" && [ -d "$d/b" ]; s=$?; rm -rf "$d"; exit $s`); err != nil {
		shim = `mv() { if [ "$1" = -nT ] && [ $# = 3 ]; then [ -e "$3" ] || [ -L "$3" ] || command mv -n "$2" "$3"; return; fi; if [ "$1" = -fT ] && [ -f "$3" ]; then command mv -f "$2" "$3"; return; fi; command mv "$@"; }` + "\n"
	}
	return sh, func(script string) (string, error) { return run(shim + script) }
}

func writeStageFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func stagingDirsIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, e := range entries {
		if e.IsDir() && len(e.Name()) == len(".modavd-import.XXXXXXXX") && strings.HasPrefix(e.Name(), ".modavd-import.") {
			found = append(found, e.Name())
		}
	}
	return found
}

// ModAVD/ModAVD#281 (1): a resource merged into a directory that is another mount gets a staging directory of its
// own in there, deeper than the cleanup of the resource's parent looks. The publish writes that directory down in
// the item's staging directory before it makes it, so the cleanup after an interruption removes both. The other mount
// is played by a stat that gives the directory another device number; the interruption kills the copy's subshell
// right after cp, as an ended adb session would, without its trap running.
func TestPublishOnOtherMountIsCleanedAfterInterruption(t *testing.T) {
	_, posix := posixShell(t)
	for _, killed := range []bool{false, true} {
		name := "finishes"
		if killed {
			name = "killed after the copy"
		}
		t.Run(name, func(t *testing.T) {
			root := filepath.ToSlash(t.TempDir())
			parent := root + "/files"
			mount := parent + "/dl" // the selected resource, already there and another mount
			stage := parent + "/.modavd-import.AbCd1234"
			writeStageFile(t, mount+"/old.bin", "old")
			writeStageFile(t, mount+"/.modavd-import.short/keep", "x") // not a staging name
			writeStageFile(t, stage+"/dl/new.bin", "new")
			// Not below the resource's parent: a list naming it must not make the cleanup touch it.
			writeStageFile(t, root+"/elsewhere/.modavd-import.ZZZZ9999/keep", "x")
			fake := `stat() { case "$3" in "` + mount + `"|"` + mount + `"/*) echo 2 ;; *) echo 1 ;; esac; }
df() { printf 'Filesystem 1K-blocks Used Available Use%% Mounted\nx 9 1 999999 1%% /\n'; }
`
			if killed {
				// The copy runs in a subshell of its own. POSIX sh has no variable for a subshell's PID ($$ is the
				// main shell's; $BASHPID is bash only, and dash and macOS' bash 3.2 leave it empty), so a child
				// shell kills its parent, the subshell. The command after it keeps the child from being exec'd
				// in the subshell's place.
				fake += "cp() { command cp \"$@\" || return; command sh -c 'kill -9 \"$PPID\"'; return 99; }\n"
			}
			_, err := posix(fake + publishCommand(stage, "dl", mount, false))
			if killed != (err != nil) {
				t.Fatalf("publish err=%v", err)
			}
			list, err := os.ReadFile(stage + "/" + importMounts)
			if err != nil || strings.TrimSpace(string(list)) != mount {
				t.Fatalf("list %q, err=%v", list, err)
			}
			deep := stagingDirsIn(t, mount)
			_, published := os.Stat(mount + "/new.bin")
			if killed {
				if len(deep) != 1 || published == nil {
					t.Fatalf("an interrupted copy left %q, published=%v", deep, published == nil)
				}
				// Another line naming a directory outside the parent, and a repeated one.
				f, err := os.OpenFile(stage+"/"+importMounts, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteString(root + "/elsewhere\n" + mount + "\n"); err != nil {
					t.Fatal(err)
				}
				f.Close()
			} else if len(deep) != 0 || published != nil {
				t.Fatalf("left %q, published=%v", deep, published == nil)
			}
			// The next import's cleanup of the resource's parent.
			g := &scriptedGuest{reply: posix}
			if err := removeStaleImportDirs(context.Background(), g.device(), []string{parent}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staging directory still there: %v", err)
			}
			if left := stagingDirsIn(t, mount); len(left) != 0 {
				t.Fatalf("staging directory on the other mount still there: %q", left)
			}
			for _, keep := range []string{mount + "/old.bin", mount + "/.modavd-import.short/keep", root + "/elsewhere/.modavd-import.ZZZZ9999/keep"} {
				if _, err := os.Stat(keep); err != nil {
					t.Fatalf("removed %s: %v", keep, err)
				}
			}
		})
	}
}

// Android can create a download directory between the existence check and mv -nT.
// Merge that directory as if it had existed at the start, keeping its own files.
func TestPublishMergesDirectoryCreatedDuringRename(t *testing.T) {
	_, posix := posixShell(t)
	for _, overwrite := range []bool{false, true} {
		parent := filepath.ToSlash(t.TempDir())
		stage, target := parent+"/.modavd-import.AbCd1234", parent+"/files"
		writeStageFile(t, stage+"/files/assets", "source")
		fake := `stat() { echo 1; }
mv() {
 if [ "$1" = -nT ] && [ "$3" = "` + target + `" ] && [ ! -e "$3" ]; then
   mkdir "$3" && printf local > "$3/save" || return 1
 fi
 if [ "$1" = -nT ]; then
   [ -e "$3" ] || [ -L "$3" ] || command mv -n "$2" "$3"
   return
 fi
 command mv "$@"
}
`
		out, err := posix(fake + publishCommand(stage, "files", target, overwrite))
		if err != nil {
			t.Fatalf("overwrite=%v: %v %s", overwrite, err, out)
		}
		for file, content := range map[string]string{"assets": "source", "save": "local"} {
			got, err := os.ReadFile(target + "/" + file)
			if err != nil || string(got) != content {
				t.Fatalf("overwrite=%v %s: %q, %v", overwrite, file, got, err)
			}
		}
	}
}

func TestPublishOverwriteMergesResources(t *testing.T) {
	_, posix := posixShell(t)
	parent := filepath.ToSlash(t.TempDir())
	stage, target := parent+"/.modavd-import.AbCd1234", parent+"/files"
	writeStageFile(t, stage+"/files/assets", "updated")
	writeStageFile(t, target+"/assets", "old")
	writeStageFile(t, target+"/save", "local")
	// Model a separate resource mount, including the staging copy used for replacement.
	fake := `stat() { case "$3" in "` + target + `"|"` + target + `"/*) echo 2 ;; *) echo 1 ;; esac; }
df() { printf 'Filesystem 1K-blocks Used Available Use%% Mounted\nx 9 1 999999 1%% /\n'; }
`
	for _, overwrite := range []bool{false, true, true} {
		out, err := posix(fake + publishCommand(stage, "files", target, overwrite))
		var exit *exec.ExitError
		if overwrite && err != nil || !overwrite && (!errors.As(err, &exit) || exit.ExitCode() != 73) {
			t.Fatalf("overwrite=%v: %v %s", overwrite, err, out)
		}
		want := "old"
		if overwrite {
			want = "updated"
		}
		for file, content := range map[string]string{"assets": want, "save": "local"} {
			got, err := os.ReadFile(target + "/" + file)
			if err != nil || string(got) != content {
				t.Fatalf("%s: %q, %v", file, got, err)
			}
		}
	}
	writeStageFile(t, stage+"/files/save/child", "file-directory conflict")
	if _, err := posix(fake + publishCommand(stage, "files", target, true)); err == nil {
		t.Fatal("replaced a file with a directory")
	}
}

// A staging directory whose other ones cannot all be removed is kept, with its list, for the next cleanup; the
// cleanup goes on with the next one and reports the failure.
func TestUnstageKeepsTheListWhenARemovalFails(t *testing.T) {
	_, posix := posixShell(t)
	root := filepath.ToSlash(t.TempDir())
	parent := root + "/files"
	stuck, done := parent+"/.modavd-import.AbCd1234", parent+"/.modavd-import.EfGh5678"
	writeStageFile(t, stuck+"/"+importMounts, parent+"/dl\n")
	writeStageFile(t, parent+"/dl/.modavd-import.QwEr5678/item", "x")
	writeStageFile(t, done+"/item", "x")
	// rm fails for the directory on the other mount only.
	fake := `rm() { case "$2" in */dl/*) return 1 ;; esac; command rm "$@"; }` + "\n"
	var logged []string
	g := &scriptedGuest{m: &Manager{Log: logx.New(func(_ logx.Level, msg string) { logged = append(logged, msg) })}, reply: func(script string) (string, error) { return posix(fake + script) }}
	dev := g.device()
	if err := removeStaleImportDirs(context.Background(), dev, []string{parent}); err != nil {
		t.Fatal(err)
	}
	if len(logged) != 1 {
		t.Fatalf("logged %q", logged)
	}
	if _, err := os.Stat(stuck + "/" + importMounts); err != nil {
		t.Fatalf("the list went with a failed removal: %v", err)
	}
	if _, err := os.Stat(done); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the next staging directory was not removed: %v", err)
	}
}

// The item's own name cannot be the list's.
func TestCopyResourceRefusesTheListName(t *testing.T) {
	g := &scriptedGuest{}
	err := copyResource(context.Background(), g.device(), g.device(), "/sdcard/Android/data/example.game/files/"+importMounts, 1, 0, "", false, &importProgress{})
	if errs.CodeOf(err) != errs.InvalidArgument || len(g.scripts) != 0 {
		t.Fatalf("err=%v scripts=%q", err, g.scripts)
	}
}

// ModAVD/ModAVD#281 (2): an import does not start while a command of an earlier one still runs on the target.
func TestCheckNoLiveImport(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
		err   error
		code  string
	}{
		{"nothing running", "", nil, ""},
		{"blank lines", "\n\r\n", nil, ""},
		{"a publish still running", "/proc/4321/cmdline\n", nil, errs.PrecheckFailed},
		{"adb failed", "", errors.New("adb: boom"), "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &scriptedGuest{reply: func(string) (string, error) { return tc.reply, tc.err }}
			err := checkNoLiveImport(context.Background(), g.device())
			if (tc.code == "") != (err == nil) || tc.code == errs.PrecheckFailed && errs.CodeOf(err) != tc.code || tc.code == "error" && errs.CodeOf(err) == errs.PrecheckFailed {
				t.Fatalf("err=%v", err)
			}
			if len(g.scripts) != 1 || strings.Contains(g.scripts[0], "modavd-import-live") {
				t.Fatalf("the check would find itself: %q", g.scripts)
			}
		})
	}
	// The commands that can outlive their adb client carry the mark.
	if cmd := publishCommand("/a/.modavd-import.AbCd1234", "x", "/a/x", false); !strings.HasPrefix(cmd, importLive) {
		t.Fatalf("publish: %q", cmd)
	}
	fakeStream(t, func(string, string) int { return 10 })
	g := &scriptedGuest{reply: func(script string) (string, error) {
		if strings.Contains(script, "pm install") {
			return "Success\n", nil
		}
		return "", nil
	}}
	if err := copyAPKs(context.Background(), g.device(), g.device(), "example.game", []string{"/data/app/x/base.apk"}, false, &importProgress{}); err != nil {
		t.Fatal(err)
	}
	installs := 0
	for _, s := range g.scripts {
		if strings.Contains(s, "pm install") {
			if installs++; !strings.HasPrefix(s, importLive) {
				t.Fatalf("pm install: %q", s)
			}
		}
	}
	if installs != 1 {
		t.Fatalf("scripts=%q", g.scripts)
	}
}

// The check on real processes: a shell carrying the mark is found until it ends, and the check does not find itself.
func TestCheckNoLiveImportOnDisk(t *testing.T) {
	sh, posix := posixShell(t)
	// The check reads the guest's /proc, which a Linux kernel has (and Git for Windows plays); macOS has none, and
	// there the check would find nothing. grep exits 1 for no match, and only more than 1 is an error.
	if out, err := posix(`set -- /proc/[0-9]*/cmdline; [ -e "$1" ] || exit 1; grep -lsF -e x /dev/null; [ $? -le 1 ]`); err != nil {
		t.Skip("no /proc with command lines here: ", out, err)
	}
	g := &scriptedGuest{reply: posix}
	if err := checkNoLiveImport(context.Background(), g.device()); err != nil {
		t.Fatalf("found something before any import: %v", err)
	}
	live := exec.Command(sh, "-c", importLive+"read x; true")
	in, err := live.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	pid := live.Process.Pid
	ended := false
	end := func() {
		if !ended {
			ended = true
			in.Close()
			if err := waitTimeout(live, 10*time.Second); err != nil {
				t.Errorf("the marked shell %d did not end: %v", pid, err)
			}
		}
	}
	t.Cleanup(end)
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := checkNoLiveImport(context.Background(), g.device())
		if errs.CodeOf(err) == errs.PrecheckFailed {
			break
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("the marked shell was not found: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	end()
	if err := checkNoLiveImport(context.Background(), g.device()); err != nil {
		t.Fatalf("still found after it ended: %v", err)
	}
}

// waitTimeout waits for cmd, and ends its own process (by the PID it started) when it does not exit in time.
func waitTimeout(cmd *exec.Cmd, d time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		cmd.Process.Kill()
		<-done
		return io.ErrNoProgress
	}
}
