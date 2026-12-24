//go:build windows

package instancearchive

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInterruptedStageOwnership(t *testing.T) {
	for _, fixture := range []string{"wrong-marker", "no-marker", "extra-file", "unexpected-directory", "hardlink"} {
		t.Run(fixture, func(t *testing.T) {
			home := t.TempDir()
			dst := filepath.Join(home, "mas_0.avd")
			stage := stageFor(dst)
			if err := os.Mkdir(stage, 0700); err != nil {
				t.Fatal(err)
			}
			external := filepath.Join(home, "untouched")
			testWrite(t, external, []byte("outside"))
			owner := filepath.Base(dst)
			if fixture == "wrong-marker" {
				owner = "mas_1.avd"
			}
			if fixture != "no-marker" {
				testWrite(t, filepath.Join(stage, stageMarker), []byte(owner))
			}
			known := filepath.Join(stage, "userdata.img")
			testWrite(t, known, []byte("known"))
			switch fixture {
			case "extra-file":
				testWrite(t, filepath.Join(stage, "foreign"), []byte("do not delete"))
			case "unexpected-directory":
				testWrite(t, filepath.Join(stage, "merge.raw", "foreign"), []byte("do not delete"))
			case "hardlink":
				if err := os.Link(external, filepath.Join(stage, "merge.raw")); err != nil {
					t.Fatal(err)
				}
			}
			err := ClearInterrupted(dst)
			if (fixture == "wrong-marker" || fixture == "no-marker") != (err == nil) {
				t.Fatalf("unexpected result %v", err)
			}
			for p, w := range map[string]string{known: "known", external: "outside"} {
				if b, e := os.ReadFile(p); e != nil || string(b) != w {
					t.Fatalf("changed %s: %v", p, e)
				}
			}
		})
	}
}
