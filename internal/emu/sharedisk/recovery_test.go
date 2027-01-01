package sharedisk

import (
	"os"
	"path/filepath"
	"testing"
)

func mustSwap(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Stop at each durable boundary and deliberately skip Close. Only the
// filesystem survives into Recover, just as after a killed writer.
func TestInterruptedSharedSwap(t *testing.T) {
	for step, name := range []string{"record", "link", "publish", "marker", "replace", "seal"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "mas_8.avd")
			v := testVolume(t, dir, "qcow2")
			expected := seed(t, v, "qcow2", false)
			v.CopyBase = copyTestSeed
			p, err := v.Prepare(t.Context(), "clone")
			mustSwap(t, err)
			if p.pending == nil {
				p.Close()
				t.Skip("no native snapshot support")
			}
			func() {
				defer p.lock.Unlock()
				mustSwap(t, p.beginSwap())
				if step >= 1 && linksSource {
					mustSwap(t, p.stageImage())
				}
				if step >= 2 {
					mustSwap(t, p.linkSource(t.Context()))
				}
				if step >= 3 {
					mustSwap(t, mark(dir, p.Result.Object))
				}
				if step >= 4 {
					mustSwap(t, replace(p.stage, p.Overlay))
				}
				if step >= 5 {
					mustSwap(t, sealImage(*p.pending, stamp(p.pending.path(objectImage), p.acquired)))
				}
			}()
			if _, err = Current(v.Overlay); err == nil {
				t.Fatal("pending swap allowed by reader")
			}
			mustSwap(t, Recover(dir))
			mustSwap(t, Recover(dir))
			id, err := Current(v.Overlay)
			mustSwap(t, err)
			fi, err := regular(v.Overlay)
			mustSwap(t, err)
			if fi.Mode().Perm()&0200 == 0 {
				t.Fatal("source became read-only")
			}
			if step < 4 {
				if id != "" {
					t.Fatal("early publication")
				}
				if _, err = os.Lstat(p.pending.dir); !os.IsNotExist(err) {
					t.Fatal("retained snapshot", err)
				}
			} else if id != p.Result.Object {
				t.Fatal("lost published image")
			}
			run(t, v, "compare", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
		})
	}
}

func TestInterruptedDetach(t *testing.T) {
	for step, name := range []string{"record", "replace", "unmark"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "mas_8.avd")
			v := testVolume(t, dir, "raw")
			expected := seed(t, v, "raw", false)
			v.CopyBase = copyTestSeed
			orig := perform(t, v, "clone")
			p, err := v.Prepare(t.Context(), "detach")
			mustSwap(t, err)
			func() {
				defer p.lock.Unlock()
				mustSwap(t, p.beginSwap())
				if step >= 1 {
					mustSwap(t, replace(p.stage, p.Overlay))
				}
				if step >= 2 {
					mustSwap(t, os.Remove(filepath.Join(dir, Marker)))
				}
			}()
			got := perform(t, v, "shared")
			if step == 0 && got.Object != orig.Object || step != 0 && got.Object != "" {
				t.Fatalf("unexpected reference %q", got.Object)
			}
			run(t, v, "compare", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
		})
	}
}

func TestRecoveryKeepsEvidence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mas_8.avd")
	v := testVolume(t, dir, "raw")
	seed(t, v, "raw", false)
	v.CopyBase = copyTestSeed
	p, err := v.Prepare(t.Context(), "clone")
	mustSwap(t, err)
	if p.pending == nil {
		p.Close()
		t.Skip("no native snapshot support")
	}
	func() {
		defer p.lock.Unlock()
		mustSwap(t, p.beginSwap())
		mustSwap(t, p.linkSource(t.Context()))
	}()
	mustSwap(t, os.Rename(v.Local, v.Local+".save"))
	if err = Recover(dir); err == nil {
		t.Fatal("missing seed accepted")
	}
	if _, err = GuardRemoval(v.parent(), dir); err == nil {
		t.Fatal("allowed removal before recovery")
	}
	for _, path := range []string{p.pending.path(objectImage), p.pending.path(p.pending.Seed), filepath.Join(dir, swapName), v.Overlay} {
		_, err = os.Lstat(path)
		mustSwap(t, err)
	}
	mustSwap(t, os.Rename(v.Local+".save", v.Local))
	mustSwap(t, Recover(dir))
}

func TestInterruptedShareOtherPublisher(t *testing.T) {
	parent := t.TempDir()
	a := testVolume(t, filepath.Join(parent, "a.avd"), "raw")
	b := testVolume(t, filepath.Join(parent, "b.avd"), "raw")
	a.CopyBase, b.CopyBase = copyTestSeed, copyTestSeed
	expected := seed(t, a, "raw", false)
	seed(t, b, "raw", false)
	p, err := a.Prepare(t.Context(), "share")
	mustSwap(t, err)
	if p.pending == nil {
		p.Close()
		t.Skip("no native snapshot support")
	}
	func() {
		defer p.lock.Unlock()
		mustSwap(t, p.beginSwap())
		if linksSource {
			mustSwap(t, p.stageImage())
		}
	}()
	other := perform(t, b, "share")
	if other.Object != p.Result.Object {
		t.Fatal("expected identical content IDs")
	}
	mustSwap(t, Recover(filepath.Dir(a.Overlay)))
	if id, err := Current(b.Overlay); err != nil || id != other.Object {
		t.Fatal("lost other publisher", err)
	}
	for _, v := range []Volume{a, b} {
		run(t, v, "compare", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
	}
}
