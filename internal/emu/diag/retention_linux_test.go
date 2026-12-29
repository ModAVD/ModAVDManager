//go:build linux && amd64

package diag

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"modavd/internal/logx"
	"modavd/internal/testutil"
)

// holdOpen has a child process keep path open, as an emulator started by another manager process does.
func holdOpen(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := exec.Command("sleep", "60")
	cmd.Stdout = f
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
}

func TestPruneKeepsLogOfRunningProcess(t *testing.T) {
	dir := testutil.TempDir(t)
	live := mkLog(t, dir, "mas_0-a.log", 10, 0)
	closed := mkLog(t, dir, "mas_0-b.log", 10, 1)
	boot := filepath.Join(dir, "mas_0-20261028-120000-bootfail")
	mkDiag(t, dir, filepath.Base(boot), 2)
	holdOpen(t, live)
	holdOpen(t, filepath.Join(boot, "summary.txt"))
	if busy, gone := FileInUse(live); !busy || gone {
		t.Fatalf("log held by a child: busy %v gone %v", busy, gone)
	}
	removed, freed, err := PruneLogDir(dir, 0, 0, 0, logx.Nop())
	if removed != 1 || freed != 10 || err == nil {
		t.Errorf("removed %d freed %d, %v; want 1 / 10 and the held folder reported", removed, freed, err)
	}
	if _, err := os.Stat(closed); !os.IsNotExist(err) {
		t.Errorf("closed log left: %v", err)
	}
	for _, path := range []string{live, filepath.Join(boot, "summary.txt"), filepath.Join(boot, "logcat.txt")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("deleted while in use: %v", err)
		}
	}
}

// What was chosen for deletion is not what is at the path any more: it stays.
func TestRemoveLogKeepsWhatChanged(t *testing.T) {
	outside := filepath.Join(testutil.TempDir(t), "keep.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	const name, boot = "mas_0-a.log", "mas_0-20261028-120000-bootfail"
	for _, tc := range []struct {
		title  string
		dir    bool
		change func(t *testing.T, path string)
	}{
		{"replaced file", false, func(t *testing.T, path string) {
			other := path + ".new"
			if err := os.WriteFile(other, make([]byte, 10), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(other, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"written to", false, func(t *testing.T, path string) {
			if err := os.WriteFile(path, make([]byte, 20), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"opened since", false, holdOpen},
		{"symbolic link", false, func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"folder instead of a file", false, func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"link to a folder", true, func(t *testing.T, path string) {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Dir(outside), path); err != nil {
				t.Fatal(err)
			}
		}},
		{"link in the folder", true, func(t *testing.T, path string) {
			if err := os.Symlink(outside, filepath.Join(path, "link")); err != nil {
				t.Fatal(err)
			}
			restoreTime(t, path)
		}},
		{"folder in the folder", true, func(t *testing.T, path string) {
			if err := os.Mkdir(filepath.Join(path, "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			restoreTime(t, path)
		}},
	} {
		t.Run(tc.title, func(t *testing.T) {
			dir := testutil.TempDir(t)
			path := filepath.Join(dir, name)
			if tc.dir {
				path = filepath.Join(dir, boot)
				mkDiag(t, dir, boot, 0)
			} else {
				mkLog(t, dir, name, 10, 0)
			}
			files, err := ManagedLogFiles(dir)
			if err != nil || len(files) != 1 {
				t.Fatalf("%+v, %v", files, err)
			}
			tc.change(t, path)
			before := names(t, dir)
			if got := RemoveLog(files[0], logx.Nop()); got != UnlinkFailed {
				t.Errorf("result %v, want failed", got)
			}
			if after := names(t, dir); len(after) != len(before) {
				t.Errorf("left %q, want %q", after, before)
			}
			if b, err := os.ReadFile(outside); err != nil || string(b) != "keep" {
				t.Errorf("file behind the link: %q, %v", b, err)
			}
			if tc.dir {
				if _, err := os.Stat(path); err != nil {
					t.Error(err)
				}
			}
		})
	}

	dir := testutil.TempDir(t)
	mkLog(t, dir, name, 10, 0)
	files, err := ManagedLogFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []UnlinkResult{UnlinkRemoved, UnlinkGone} {
		if got := RemoveLog(files[0], logx.Nop()); got != want {
			t.Errorf("result %v, want %v", got, want)
		}
	}
}

// restoreTime gives the folder the time it had when it was chosen, so that only its content differs.
func restoreTime(t *testing.T, path string) {
	t.Helper()
	if err := os.Chtimes(path, logFixtureTime, logFixtureTime); err != nil {
		t.Fatal(err)
	}
}
