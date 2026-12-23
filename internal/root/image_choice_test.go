package root

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"modavd/internal/testutil"
)

// TestImageChoiceRules: the image item is met by Android 14, or, only where the new engine is usable, by Android 17.
// A root that has Android 14 never differs from the classic-only check.
func TestImageChoiceRules(t *testing.T) {
	for _, c := range []struct {
		name               string
		in                 ImageChoice
		satisfied, differs bool
		by                 []string
	}{
		{"neither, new engine unusable", ImageChoice{}, false, false, []string{}},
		{"Android 14 only, new engine unusable", ImageChoice{Classic: true}, true, false, []string{"classic"}},
		{"Android 17 only, new engine unusable: does not count", ImageChoice{Next: true}, false, false, []string{}},
		{"neither, new engine usable", ImageChoice{Available: true}, false, true, []string{}},
		{"Android 14 only, new engine usable", ImageChoice{Available: true, Classic: true}, true, false, []string{"classic"}},
		{"Android 17 only, new engine usable", ImageChoice{Available: true, Next: true}, true, true, []string{"next"}},
		{"both, new engine usable", ImageChoice{Available: true, Classic: true, Next: true}, true, false, []string{"classic", "next"}},
	} {
		if got := c.in.Satisfied(); got != c.satisfied {
			t.Errorf("%s: Satisfied = %v, want %v", c.name, got, c.satisfied)
		}
		if got := c.in.Differs(); got != c.differs {
			t.Errorf("%s: Differs = %v, want %v", c.name, got, c.differs)
		}
		if got := c.in.SatisfiedBy(); !reflect.DeepEqual(got, c.by) {
			t.Errorf("%s: SatisfiedBy = %#v, want %#v", c.name, got, c.by)
		}
	}
}

// TestImageChoiceReadsDisk: the state is what is on disk, whichever entry put it there.
func TestImageChoiceReadsDisk(t *testing.T) {
	r, err := New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	put := func(c SDKComponent) {
		t.Helper()
		dir := c.Dir(r.RuntimeSDK())
		for _, f := range c.StatusFiles {
			p := filepath.Join(dir, f)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := r.ImageChoice(true); got != (ImageChoice{Available: true}) {
		t.Fatalf("empty root: %+v", got)
	}
	put(NextSystemImageComponent())
	if CurrentPlatform().MirrorOS == "macos" {
		if r.ImageChoice(true).Satisfied() {
			t.Fatal("x86_64 image must not satisfy a Mac root")
		}
		put(DarwinNextImage())
		if r.ImageChoice(true).Satisfied() {
			t.Fatal("unverified ARM64 files must not count as an installed image")
		}
		return
	}
	if got := r.ImageChoice(true); got != (ImageChoice{Available: true, Next: true}) {
		t.Fatalf("Android 17 only: %+v", got)
	}
	// where the new engine is not usable its image is not even looked at
	if got := r.ImageChoice(false); got != (ImageChoice{}) {
		t.Fatalf("Android 17 only, engine unusable: %+v", got)
	}
	for _, c := range SDKComponents() {
		if c.ID == "system-image" {
			put(c)
		}
	}
	if got := r.ImageChoice(true); got != (ImageChoice{Available: true, Classic: !CurrentPlatform().Linux(), Next: true}) {
		t.Fatalf("both: %+v", got)
	}
}
