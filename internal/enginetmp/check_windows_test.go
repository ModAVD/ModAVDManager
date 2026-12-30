package enginetmp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// giveAway makes another account the owner of path (LOCAL SERVICE, which the engine does not trust either).
func giveAway(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("icacls.exe", path, "/setowner", "*S-1-5-19").CombinedOutput(); err != nil {
		t.Skipf("changing the owner needs an elevated administrator: %v %s", err, out)
	}
	if owner, err := OwnerOf(path); err != nil || owner != OwnerOther {
		t.Fatalf("owner = %v, %v", owner, err)
	}
}

func setup(t *testing.T) (root, own string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	return root, filepath.Join(root, "runtime", "next", "tmp")
}

func TestPrepareKeepsTheRoot(t *testing.T) {
	root, own := setup(t)
	for range 2 {
		if got, err := Prepare(root, own); err != nil || got != own {
			t.Fatalf("Prepare = %q, %v", got, err)
		}
	}
	if _, err := os.Stat(Fallback(root, os.Getenv("LOCALAPPDATA"))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("made the fallback: %v", err)
	}
}

func TestPrepareLeavesAnotherAccountsFolder(t *testing.T) {
	root, own := setup(t)
	giveAway(t, root)
	got, err := Prepare(root, own)
	if err != nil || got != Fallback(root, os.Getenv("LOCALAPPDATA")) {
		t.Fatalf("Prepare = %q, %v", got, err)
	}
	if err := Check(got); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "runtime")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wrote into the refused folder: %v", err)
	}
	var p *Problem
	if err := Check(own); !errors.As(err, &p) || p.Path != root || p.Link || p.Owner != OwnerOther {
		t.Fatalf("Check = %v", err)
	}
}

func TestPrepareLeavesAnotherAccountsTemp(t *testing.T) {
	root, own := setup(t)
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	giveAway(t, own)
	if got, err := Prepare(root, own); err != nil || got != Fallback(root, os.Getenv("LOCALAPPDATA")) {
		t.Fatalf("Prepare = %q, %v", got, err)
	}
}

func TestPrepareLeavesALink(t *testing.T) {
	root, _ := setup(t)
	link := filepath.Join(t.TempDir(), "link")
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, root).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	own := filepath.Join(link, "runtime", "next", "tmp")
	var p *Problem
	if err := Check(own); !errors.As(err, &p) || !p.Link || p.Path != link {
		t.Fatalf("Check = %v", err)
	}
	if got, err := Prepare(link, own); err != nil || got != Fallback(link, os.Getenv("LOCALAPPDATA")) {
		t.Fatalf("Prepare = %q, %v", got, err)
	}
}

func TestPrepareFailsWithoutAnyDirectory(t *testing.T) {
	root, own := setup(t)
	giveAway(t, root)
	giveAway(t, os.Getenv("LOCALAPPDATA"))
	if got, err := Prepare(root, own); err == nil {
		t.Fatalf("Prepare = %q", got)
	}
	t.Setenv("LOCALAPPDATA", "")
	if got, err := Prepare(root, own); err == nil {
		t.Fatalf("Prepare without LOCALAPPDATA = %q", got)
	}
}
