//go:build archcheck

package archcheck

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var targets = flag.String("targets", "darwin,darwin-nocgo,linux,windows", "production graphs and compile checks to run on this host")

func TestProductionGraphs(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range strings.Split(*targets, ",") {
		t.Run(target, func(t *testing.T) {
			var env []string
			arch := "amd64"
			switch target {
			case "darwin":
				// Never set GOOS/GOARCH or turn on cgo here to disguise the caller.
				arch = "arm64"
			case "darwin-nocgo":
				arch = "arm64"
				env = []string{"GOOS=darwin", "GOARCH=" + arch, "CGO_ENABLED=0"}
			case "windows", "linux":
				env = []string{"GOOS=" + target, "GOARCH=" + arch, "CGO_ENABLED=0"}
			default:
				t.Fatalf("unknown graph target %q", target)
			}
			run := func(name string, args ...string) []byte {
				t.Helper()
				cmd := exec.Command(name, args...)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), env...)
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("%s %v: %v\n%s", name, args, err, stderr.String())
				}
				return out
			}
			goenv := strings.Fields(string(run("go", "env", "GOHOSTOS", "GOHOSTARCH", "GOOS", "GOARCH", "CGO_ENABLED")))
			if target == "darwin" {
				machine := strings.TrimSpace(string(run("uname", "-m")))
				if err := checkDarwinHost(machine, goenv); err != nil {
					t.Fatal(err)
				}
				t.Logf("uname -m=%s, macOS SDK=%s", machine, strings.TrimSpace(string(run("xcrun", "--sdk", "macosx", "--show-sdk-version"))))
			}
			t.Logf("GOHOSTOS GOHOSTARCH GOOS GOARCH CGO_ENABLED=%v\n%s", goenv, run("go", "env", "-json", "GOVERSION", "GOFLAGS", "CC"))
			if target == "darwin-nocgo" {
				// Include test packages here. A production-only graph misses
				// tests that reference implementations excluded without cgo.
				if len(goenv) != 5 || strings.Join(goenv[2:], "/") != "darwin/arm64/0" {
					t.Fatalf("unexpected cross-build environment: %v", goenv)
				}
				run("go", "list", "-deps", "-test", "-export", "./...")
				return
			}
			if err := checkModules(run("go", "mod", "edit", "-json")); err != nil {
				t.Fatal(err)
			}
			g, err := decodeGraph(bytes.NewReader(run("go", "list", "-deps", "-export", "-json", "./...")))
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{
				"modavd", "modavd/cmd/modavd-gui", "modavd/cmd/modavd-proxyd",
				internal + "cli", internal + "ui", internal + "mcp", internal + "engine", internal + "root", emu, contract,
			} {
				if err := g.requireMain(path); err != nil {
					t.Fatal(err)
				}
			}
			if target == "darwin" {
				if err := g.checkDarwinFiles(); err != nil {
					t.Fatal(err)
				}
			}

			// Use the compiler archives from this same graph for go/types.
			// unsafe is built in, and test-only packages have no production archive.
			exports := make(map[string]string, len(g))
			for path, pkg := range g {
				if path != "unsafe" && len(pkg.GoFiles)+len(pkg.CgoFiles) != 0 && pkg.Export == "" {
					t.Fatalf("missing compiler export for %s", path)
				}
				exports[path] = pkg.Export
			}
			var packages, source, cgo, tests, external int
			for _, p := range g {
				if !p.local() {
					continue
				}
				packages++
				source += len(p.GoFiles)
				cgo += len(p.CgoFiles)
				tests += len(p.TestImports)
				external += len(p.XTestImports)
			}
			t.Logf("%d packages, %d in main module: GoFiles=%d CgoFiles=%d (test-only edges excluded: TestImports=%d XTestImports=%d)", len(g), packages, source, cgo, tests, external)
			findings, err := analyze(g, arch, exports)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkExceptions(target, findings); err != nil {
				t.Error(fmt.Errorf("%s: %w", target, err))
			}
		})
	}
}
