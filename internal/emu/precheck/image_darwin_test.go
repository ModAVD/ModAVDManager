//go:build darwin && arm64

package precheck

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestDarwinCheckIsNotLaunchVerification(t *testing.T) {
	c := Checker{Root: &root.Root{Dir: t.TempDir()}}
	image := root.DarwinNextImage()
	dir := image.Dir(c.Root.RuntimeSDK())
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range image.StatusFiles {
		data := "modified"
		if name == root.EngineProps {
			data = testutil.Play37Properties
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, launch := range []bool{false, true} {
		result := c.platformCheckItems(launch)[0]
		if result.OK == nil || *result.OK == launch {
			t.Fatalf("launch=%t: %+v", launch, result)
		}
	}
}
