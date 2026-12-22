package archcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const darwinList = `{"ImportPath":"modavd/internal/macos","Module":{"Main":true},
"GoFiles":["generation_darwin.go","types_darwin.go"],"CgoFiles":["proc_darwin.go","other.go"],"Imports":["C"]}
{"ImportPath":"modavd/internal/posix/generation","Module":{"Main":true},"GoFiles":["launcher.go","recovery.go","schema.go","store.go"]}
{"ImportPath":"modavd/internal/posix","Module":{"Main":true},"GoFiles":["sync_darwin.go"]}
{"ImportPath":"modavd/internal/adb","Module":{"Main":true},"GoFiles":["readonly_darwin.go"]}`

func TestDarwinGraph(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(graph)
		want   string
	}{
		{"complete", nil, ""},
		{"no cgo", nil, "CGO_ENABLED=1"},
		{"missing package", func(g graph) { delete(g, internal+"posix/generation") }, "posix/generation"},
		{"missing proc", func(g graph) { g[internal+"macos"].CgoFiles = []string{"other.go"} }, "proc_darwin.go in CgoFiles"},
		{"ignored required source", func(g graph) {
			p := g[internal+"adb"]
			p.GoFiles, p.IgnoredGoFiles = nil, p.GoFiles
		}, "readonly_darwin.go in GoFiles"},
		{"truncated graph", nil, "unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := darwinList
			env := []string{"darwin", "arm64", "darwin", "arm64", "1"}
			if tc.name == "no cgo" {
				env[4] = "0"
			}
			if tc.name == "truncated graph" {
				data = data[:len(data)-1]
			}
			err := checkDarwinHost("arm64", env)
			if err == nil {
				var g graph
				g, err = decodeGraph(strings.NewReader(data))
				if err == nil {
					if tc.change != nil {
						tc.change(g)
					}
					err = g.checkDarwinFiles()
				}
			}
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCrossTargets(t *testing.T) {
	for _, tc := range []struct{ target, os, arch string }{
		{"linux", "linux", "amd64"},
		{"windows", "windows", "amd64"},
		{"darwin-nocgo", "darwin", "arm64"},
	} {
		env := []string{"linux", "amd64", tc.os, tc.arch, "0"}
		if err := checkCrossTarget(tc.target, tc.arch, env); err != nil {
			t.Fatal(err)
		}
		for _, bad := range [][]string{
			env[:4],
			{"linux", "amd64", "freebsd", tc.arch, "0"},
			{"linux", "amd64", tc.os, "386", "0"},
			{"linux", "amd64", tc.os, tc.arch, "1"},
		} {
			if checkCrossTarget(tc.target, tc.arch, bad) == nil {
				t.Errorf("%s accepted %v", tc.target, bad)
			}
		}
	}
}

func TestIncompleteGraph(t *testing.T) {
	if checkDarwinHost("arm64", []string{"linux", "amd64", "darwin", "arm64", "1"}) == nil ||
		checkDarwinHost("x86_64", []string{"darwin", "arm64", "darwin", "arm64", "1"}) == nil {
		t.Fatal("cross build passed as native")
	}
	for _, data := range []string{"", `{}`, darwinList + darwinList,
		`{"ImportPath":"p","Error":{"Err":"broken"}}`,
		`{"ImportPath":"p","DepsErrors":[{"Err":"broken"}]}`,
		`{"ImportPath":"p","Incomplete":true}`,
		`{"ImportPath":"p","Imports":["missing"]}`} {
		if _, err := decodeGraph(strings.NewReader(data)); err == nil {
			t.Errorf("accepted %q", data)
		}
	}
	for _, data := range []string{
		strings.Replace(darwinList, "sync_darwin.go", "sync_linux.go", 1),
		strings.Replace(darwinList, "store.go", "missing.go", 1),
		strings.Replace(darwinList, "CgoFiles", "IgnoredGoFiles", 1),
		strings.Replace(darwinList, `"Main":true`, `"Main":false`, 1),
	} {
		g, err := decodeGraph(strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if err := g.checkDarwinFiles(); err == nil {
			t.Errorf("accepted incomplete package %s", data)
		}
	}
}

func TestImportBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		chain  []string
		reject bool
	}{
		{"reverse", []string{"root", "engine"}, true},
		{"transitive", []string{"engine", "helper", "emu"}, true},
		{"back to parent", []string{"emu/boot", "helper", "emu"}, true},
		{"contract", []string{"emu/contract", "emu/disk"}, true},
		{"launch", []string{"cli", "emu/hostlaunch"}, true},
		{"window", []string{"ui", "helper", "emu/window"}, true},
		{"generation", []string{"mcp", "helper", "posix/generation"}, true},
		{"facade", []string{"ui", "emu", "emu/window"}, false},
		{"data", []string{"cli", "emu/contract"}, false},
		{"transition", []string{"engine", "root"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := graph{}
			imports := map[edge][]finding{}
			for i, k := range tc.chain {
				path := internal + k
				g[path] = &listedPackage{ImportPath: path, Module: &module{true}, TestImports: []string{emu}, XTestImports: []string{internal + "engine"}}
				if i == 0 {
					continue
				}
				from := internal + tc.chain[i-1]
				g[from].Imports = []string{path}
				imports[edge{from, path}] = []finding{{site: site{"bad.go", "import", path}, line: 4}}
			}
			hits := checkImports(g, imports)
			if (len(hits) > 0) != tc.reject {
				t.Fatalf("findings: %+v", hits)
			}
			if tc.reject {
				err := compareLimits(nil, hits)
				for _, part := range []string{"bad.go:4", "import -> " + internal + tc.chain[len(tc.chain)-1], internal + strings.Join(tc.chain, " -> "+internal)} {
					if err == nil || !strings.Contains(err.Error(), part) {
						t.Fatalf("missing %q in %v", part, err)
					}
				}
			}
		})
	}
}

func TestExternalRPCImportSite(t *testing.T) {
	const grpc = "google.golang.org/grpc"
	g := graph{
		"app":       {Name: "main", Module: &module{true}, Imports: []string{"adapter"}},
		"adapter":   {Module: &module{true}, Imports: []string{"library"}},
		"library":   {Imports: []string{"transport"}},
		"transport": {Imports: []string{grpc}},
		grpc:        {},
	}
	imports := map[edge][]finding{
		{"app", "adapter"}:     {{site: site{"main.go", "import", "adapter"}, line: 3}},
		{"adapter", "library"}: {{site: site{"adapter.go", "import", "library"}, line: 8}},
	}
	hits := checkImports(g, imports)
	if len(hits) != 1 || hits[0].file != "adapter.go" || hits[0].line != 8 ||
		hits[0].rule != "app -> adapter -> library -> transport -> "+grpc {
		t.Fatalf("wrong local import or path: %+v", hits)
	}
}

func TestWindowDependencies(t *testing.T) {
	const grpc = "google.golang.org/grpc/credentials"
	g := graph{
		"modavd":  {Name: "main", ImportPath: "modavd", Module: &module{true}, Imports: []string{"library"}},
		"library": {ImportPath: "library", Imports: []string{grpc}}, grpc: {ImportPath: grpc},
	}
	if hits := checkImports(g, nil); len(hits) != 1 || !strings.Contains(hits[0].rule, "library -> "+grpc) {
		t.Fatalf("missed transitive grpc: %v", hits)
	}
	for _, raw := range []string{`{"Require":[{"Path":"google.golang.org/protobuf"}]}`, `{"Replace":[{"New":{"Path":"google.golang.org/grpc"}}]}`} {
		if checkModules([]byte(raw)) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if err := checkModules([]byte(`{"Require":[{"Path":"example.org/protobuf-tools"}]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestMainModuleSources(t *testing.T) {
	dir := t.TempDir()
	for file, body := range map[string]string{
		"plain.go":  "package root; func CurrentPlatform(){}; var indirect=CurrentPlatform",
		"native.go": "package root; import \"C\"; func original(){CurrentPlatform()}",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g := graph{
		"runtime":         {ImportPath: "runtime", GoFiles: []string{"not-on-disk.go"}},
		"other":           {ImportPath: "other", Module: &module{false}, CgoFiles: []string{"not-on-disk.go"}},
		internal + "root": {ImportPath: internal + "root", Dir: dir, Module: &module{true}, GoFiles: []string{"plain.go"}, CgoFiles: []string{"native.go"}, IgnoredGoFiles: []string{"not-on-disk.go"}},
	}
	hits, err := analyze(g, "arm64", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].file != "internal/root/plain.go" || hits[1].file != "internal/root/native.go" {
		t.Fatalf("wrong source set: %+v", hits)
	}
}

// Compile isolated, minimal packages so the tests exercise real object and
// receiver resolution without changing the checkout or importing host code.
type fixturePackages map[string]*types.Package

func (p fixturePackages) Import(path string) (*types.Package, error) {
	if pkg := p[path]; pkg != nil {
		return pkg, nil
	}
	return nil, fmt.Errorf("unexpected fixture import %q", path)
}

func TestTypedReferences(t *testing.T) {
	fs := token.NewFileSet()
	deps := fixturePackages{}
	cfg := &types.Config{Importer: deps}
	for path, src := range map[string]string{
		"runtime":           `package runtime; const GOOS="darwin"; const GOARCH="arm64"`,
		"os":                `package os; func Getenv(string)string{return ""};func LookupEnv(string)(string,bool){return "",false}`,
		internal + "root":   `package root; func CurrentPlatform() string{return ""}; type Root struct{}; func(Root)ReleaseNextLease(int){}`,
		internal + "adb":    `package adb; type NextSession struct{}; func(NextSession)EmuKill(){}`,
		internal + "host":   `package host; type Process struct{ PID int }; func(Process)Kill(){}`,
		internal + "engine": `package engine; const PreviewEnv="MODAVD_PREVIEW_ENGINES";func PreviewEnabled()bool{return false}`,
	} {
		f, err := parser.ParseFile(fs, "dep.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		deps[path], err = cfg.Check(path, fs, []*ast.File{f}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, src, want string }{
		{"second initializer", `import rt "runtime"; var first,second="x",rt.GOOS`, "runtime.GOOS"},
		{"aliased runtime", `import rt "runtime"; const host=rt.GOOS`, "runtime.GOOS"},
		{"dot import", `import . "runtime"; var arch=GOARCH`, "runtime.GOARCH"},
		{"function value", `import r "modavd/internal/root"; var query=r.CurrentPlatform`, "root.CurrentPlatform"},
		{"dot probe", `import . "modavd/internal/root"; func f(){ CurrentPlatform() }`, "root.CurrentPlatform"},
		{"preview alias", `import env "os";import e "modavd/internal/engine"; var flag=env.Getenv(e.PreviewEnv)`, "os.Getenv(MODAVD_PREVIEW_ENGINES)"},
		{"preview constant", `import . "os"; var _,on=LookupEnv("MODAVD_"+"PREVIEW_ENGINES")`, "os.LookupEnv(MODAVD_PREVIEW_ENGINES)"},
		{"preview reader", `import "os"; var read=os.Getenv`, "os.Getenv(dynamic)"},
		{"preview wrapper", `import e "modavd/internal/engine"; var f=e.PreviewEnabled`, "engine.PreviewEnabled"},
		{"release reservation", `import r "modavd/internal/root"; var release=r.Root{}.ReleaseNextLease`, "root.Root.ReleaseNextLease"},
		{"console shutdown", `import a "modavd/internal/adb"; var stop=a.NextSession{}.EmuKill`, "adb.NextSession.EmuKill"},
		{"method value", `import h "modavd/internal/host"; var kill=h.Process{}.Kill`, "host.Process.Kill"},
		{"read-only", `import h "modavd/internal/host";func pid(p h.Process) int{return p.PID}`, ""},
		{"shadow", `type T struct{GOOS int};func(T)Kill(){};func f(){runtime:=T{};_=runtime.GOOS;runtime.Kill()}`, ""},
		{"unrelated key", `import "os";var name=os.Getenv("USER")`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := parser.ParseFile(fs, "bad.go", "package ui\n"+tc.src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			hits, err := checkSources(fs, cfg, internal+"ui", internal+"ui", []*ast.File{f})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "second initializer" && (len(hits) != 1 || hits[0].caller != "var.second") {
				t.Fatalf("wrong caller: %+v", hits)
			}
			if tc.want == "" && len(hits) == 0 {
				return
			}
			if len(hits) != 1 || hits[0].file != "bad.go" || hits[0].symbol != tc.want || !strings.Contains(hits[0].rule, " -> ") {
				t.Fatalf("got %+v, want %q", hits, tc.want)
			}
		})
	}
}
