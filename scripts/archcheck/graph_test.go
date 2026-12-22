package archcheck

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

const internal = "modavd/internal/"

// Only Imports forms the production graph. TestImports and XTestImports are
// reported separately, never followed or mixed with production sources.
type listedPackage struct {
	ImportPath, Dir, Name, Export      string
	Imports, TestImports, XTestImports []string
	GoFiles, CgoFiles, IgnoredGoFiles  []string
	Module                             *module
	Error                              *listError
	DepsErrors                         []listError
	Incomplete                         bool
}

type module struct{ Main bool }
type listError struct{ Err string }
type graph map[string]*listedPackage

func (pkg *listedPackage) local() bool {
	return pkg.Module != nil && pkg.Module.Main
}

func decodeGraph(r io.Reader) (graph, error) {
	g := graph{}
	dec := json.NewDecoder(r)
	for {
		var pkg listedPackage
		err := dec.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("go list at byte %d: %w", dec.InputOffset(), err)
		}
		if pkg.ImportPath == "" || g[pkg.ImportPath] != nil {
			return nil, fmt.Errorf("empty or duplicate import path %q", pkg.ImportPath)
		}
		if pkg.Error != nil || len(pkg.DepsErrors) != 0 || pkg.Incomplete {
			return nil, fmt.Errorf("%s: Error=%v DepsErrors=%v Incomplete=%v", pkg.ImportPath, pkg.Error, pkg.DepsErrors, pkg.Incomplete)
		}
		g[pkg.ImportPath] = &pkg
	}
	if len(g) == 0 {
		return nil, fmt.Errorf("empty production graph")
	}
	for path, pkg := range g {
		for _, dep := range pkg.Imports {
			if dep != "C" && g[dep] == nil {
				return nil, fmt.Errorf("incomplete graph: %s imports missing %s", path, dep)
			}
		}
	}
	return g, nil
}

func (g graph) requireMain(path string) error {
	pkg := g[path]
	if pkg == nil || !pkg.local() {
		return fmt.Errorf("missing main-module package %s", path)
	}
	return nil
}

func checkDarwinHost(machine string, env []string) error {
	want := []string{"darwin", "arm64", "darwin", "arm64", "1"}
	if machine != "arm64" || !slices.Equal(env, want) {
		return fmt.Errorf("native Darwin arm64 with CGO_ENABLED=1 required: uname -m=%q, GOHOSTOS GOHOSTARCH GOOS GOARCH CGO_ENABLED=%q", machine, env)
	}
	return nil
}

func checkCrossTarget(target, arch string, env []string) error {
	want := []string{strings.TrimSuffix(target, "-nocgo"), arch, "0"}
	if len(env) != 5 || !slices.Equal(env[2:], want) {
		return fmt.Errorf("expected GOOS GOARCH CGO_ENABLED=%v, got go env %v", want, env)
	}
	return nil
}

func (g graph) checkDarwinFiles() error {
	for _, r := range []struct {
		path              string
		goFiles, cgoFiles []string
	}{
		{"macos", []string{"generation_darwin.go", "types_darwin.go"}, []string{"proc_darwin.go"}},
		{"posix/generation", []string{"launcher.go", "recovery.go", "schema.go", "store.go"}, nil},
		{"posix", []string{"sync_darwin.go"}, nil},
		{"adb", []string{"readonly_darwin.go"}, nil},
	} {
		if err := g.requireMain(internal + r.path); err != nil {
			return err
		}
		pkg := g[internal+r.path]
		for field, files := range map[string][]string{"GoFiles": r.goFiles, "CgoFiles": r.cgoFiles} {
			active := pkg.GoFiles
			if field == "CgoFiles" {
				active = pkg.CgoFiles
			}
			for _, file := range files {
				if slices.Contains(pkg.IgnoredGoFiles, file) || !slices.Contains(active, file) {
					return fmt.Errorf("%s: require %s in %s (IgnoredGoFiles=%v)", pkg.ImportPath, file, field, pkg.IgnoredGoFiles)
				}
			}
		}
	}
	return nil
}

func under(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func forbiddenRPC(path string) bool {
	for _, prefix := range []string{"google.golang.org/grpc", "google.golang.org/protobuf", "github.com/golang/protobuf", "github.com/gogo/protobuf"} {
		if under(path, prefix) {
			return true
		}
	}
	return false
}

// Walk direct imports breadth first so diagnostics contain an actual short
// path, including intermediate packages, instead of just a transitive set.
func (g graph) walk(src string, visit func(from, to string, chain []string) bool) {
	seen := map[string]bool{src: true}
	queue := [][]string{{src}}
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		from := path[len(path)-1]
		for _, to := range g[from].Imports {
			if to == "C" {
				continue
			}
			chain := append(slices.Clip(path), to)
			if !visit(from, to, chain) || seen[to] {
				continue
			}
			seen[to] = true
			queue = append(queue, chain)
		}
	}
}

// Packages imported by an executable are checked transitively. Check go.mod
// as well, including an unused requirement or a module reached via replace.
func checkModules(data []byte) error {
	type mod struct{ Path string }
	var file struct {
		Require []mod
		Replace []struct{ Old, New mod }
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return err
	}
	paths := file.Require
	for _, r := range file.Replace {
		paths = append(paths, r.Old, r.New)
	}
	for _, m := range paths {
		if forbiddenRPC(m.Path) {
			return fmt.Errorf("go.mod -> %s: window RPC belongs in Core", m.Path)
		}
	}
	return nil
}
