package archcheck

import (
	"io/fs"
	"os"
	"path"
	"regexp"
	"testing"
)

// Check all platforms' files, even when build tags exclude them on this host.
func TestEmuLayout(t *testing.T) {
	tree := os.DirFS("../../internal/emu")
	check := func(index, glob, pattern string) {
		t.Helper()
		files, err := fs.Glob(tree, glob)
		if err != nil || len(files) == 0 {
			t.Fatalf("internal/emu/%s: no matching files (%v)", glob, err)
		}
		data, err := fs.ReadFile(tree, index)
		if err != nil {
			t.Fatal(err)
		}

		listed := make(map[string]bool)
		for _, file := range files {
			if dir := path.Dir(file); dir != "." {
				file = dir + "/README.md"
			}
			listed[file] = false
		}
		for _, link := range regexp.MustCompile(pattern).FindAllSubmatch(data, -1) {
			target := string(link[1])
			if _, ok := listed[target]; !ok {
				t.Errorf("internal/emu/%s links to obsolete entry %s", index, target)
				continue
			}
			listed[target] = true
		}
		for target, found := range listed {
			if _, err := fs.Stat(tree, target); err != nil {
				t.Error(err)
			}
			if !found {
				t.Errorf("internal/emu/%s missing from %s; check the owning package before adding an entry", target, index)
			}
		}
	}
	check("ROOT_FILES.md", "*.go", `\]\((?:\./)?([\w.-]+\.go)(?:#[^)]*)?\)`)
	check("README.md", "*/*.go", `\]\((?:\./)?([\w-]+/README\.md)(?:#[^)]*)?\)`)
}
