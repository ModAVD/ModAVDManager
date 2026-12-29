package archcheck

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// A budget is tied to a declaration and symbol, never to an entire directory
// or the total number of occurrences in a package.
type site struct{ file, caller, symbol string }
type finding struct {
	site
	line int
	rule string
}

type edge struct{ from, to string }

func sourceName(pkg *listedPackage, file string) string {
	return strings.TrimPrefix(pkg.ImportPath+"/", "modavd/") + file
}

func analyze(g graph, arch string, exports map[string]string) ([]finding, error) {
	fs := token.NewFileSet()
	imp := importer.ForCompiler(fs, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})
	cfg := types.Config{Importer: imp, Sizes: types.SizesFor("gc", arch), FakeImportC: true}
	var findings []finding
	imports := map[edge][]finding{}
	routes := g.bypasses()
	for _, path := range slices.Sorted(maps.Keys(g)) {
		pkg := g[path]
		if !pkg.local() {
			continue
		}
		var files []*ast.File
		for _, name := range slices.Concat(pkg.GoFiles, pkg.CgoFiles) {
			// Analyze original cgo source, not the compiler's generated wrappers.
			file := sourceName(pkg, name)
			src, err := os.ReadFile(filepath.Join(pkg.Dir, name))
			if err != nil {
				return nil, err
			}
			f, err := parser.ParseFile(fs, file, src, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
			for _, spec := range f.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return nil, err
				}
				key := edge{pkg.ImportPath, path}
				imports[key] = append(imports[key], finding{site: site{file, "import", path}, line: fs.PositionFor(spec.Pos(), false).Line})
			}
		}
		if len(files) == 0 {
			continue
		}
		hits, err := checkSources(fs, &cfg, pkg.ImportPath, routes[pkg.ImportPath], files)
		if err != nil {
			return nil, err
		}
		findings = append(findings, hits...)
	}
	return append(findings, checkImports(g, imports)...), nil
}

func checkSources(fs *token.FileSet, cfg *types.Config, path, route string, files []*ast.File) ([]finding, error) {
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}
	if _, err := cfg.Check(path, fs, files, info); err != nil {
		return nil, fmt.Errorf("type checking %s: %w", path, err)
	}
	var out []finding
	scan := func(caller string, node ast.Node) {
		// Remember direct calls so a reference to os.Getenv passed as a
		// function value cannot be mistaken for a harmless constant-key read.
		calls := map[*ast.Ident]*ast.CallExpr{}
		ast.Inspect(node, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				switch fn := ast.Unparen(n.Fun).(type) {
				case *ast.SelectorExpr:
					calls[fn.Sel] = n
				case *ast.Ident:
					calls[fn] = n
				}
			case *ast.Ident:
				obj := info.Uses[n]
				if obj == nil || obj.Pkg() == nil {
					break
				}
				target, rule := reference(path, route, obj, calls[n], info)
				if path == internal+"engine" && obj.Pkg().Path() == path && fs.PositionFor(obj.Pos(), false).Filename == "internal/engine/host.go" && fs.PositionFor(n.Pos(), false).Filename != "internal/engine/host.go" {
					target, rule = "engine."+obj.Name(), "pure engine -> host adapter"
				}
				if rule != "" {
					pos := fs.PositionFor(n.Pos(), false)
					out = append(out, finding{site{pos.Filename, caller, target}, pos.Line, rule})
				}
			}
			return true
		})
	}
	for _, f := range files {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				name := d.Name.Name
				if d.Recv != nil {
					name = strings.TrimPrefix(types.ExprString(d.Recv.List[0].Type), "*") + "." + name
				}
				scan(name, d)
			case *ast.GenDecl:
				for _, sp := range d.Specs {
					switch sp := sp.(type) {
					case *ast.ValueSpec:
						// Attribute parallel initializers separately. A shared type or a
						// multi-result call belongs to the whole declaration, once.
						names := make([]string, len(sp.Names))
						for i, id := range sp.Names {
							names[i] = id.Name
						}
						prefix := d.Tok.String() + "."
						group := prefix + strings.Join(names, ",")
						if len(sp.Values) != len(names) {
							scan(group, sp)
							continue
						}
						if sp.Type != nil {
							scan(group, sp.Type)
						}
						for i, value := range sp.Values {
							scan(prefix+names[i], value)
						}
					case *ast.TypeSpec:
						scan("type."+sp.Name.Name, sp)
					}
				}
			}
		}
	}
	return out, nil
}

func reference(src, route string, obj types.Object, call *ast.CallExpr, info *types.Info) (string, string) {
	pkg := obj.Pkg().Path()
	name := obj.Name()
	// Only package-scope objects have these meanings. A field or method
	// named GOOS or CurrentPlatform must not be treated as a host probe.
	if obj.Parent() == obj.Pkg().Scope() {
		switch {
		case pkg == "runtime" && (name == "GOOS" || name == "GOARCH"),
			pkg == internal+"root" && name == "CurrentPlatform",
			pkg == internal+"engine" && name == "PreviewEnabled":
			return strings.TrimPrefix(pkg, internal) + "." + name, "business -> host probe"
		case (pkg == "os" || pkg == "syscall") && (name == "Getenv" || name == "LookupEnv"):
			key := "dynamic"
			if call != nil && len(call.Args) == 1 {
				if v := info.Types[call.Args[0]].Value; v != nil && v.Kind() == constant.String {
					key = constant.StringVal(v)
					if key != "MODAVD_PREVIEW_ENGINES" {
						return "", ""
					}
				}
			}
			return pkg + "." + name + "(" + key + ")", "business -> preview environment"
		}
	}
	fn, ok := obj.(*types.Func)
	if !ok || pkg == src {
		return "", ""
	}
	if under(src, contract) {
		route = contract
	}
	if route != "" && forbiddenAction(src, pkg, name) {
		if recv := fn.Signature().Recv(); recv != nil {
			t := types.TypeString(recv.Type(), func(*types.Package) string { return "" })
			name = strings.TrimPrefix(t, "*") + "." + name
		}
		return strings.TrimPrefix(pkg, internal) + "." + name, route + " -> " + pkg + " (bypasses emu)"
	}
	return "", ""
}

func forbiddenAction(src, pkg, name string) bool {
	// The entry packages and shared contracts may display values from mixed
	// packages. A method value is still an operation even without a call here.
	if frontend(src) || under(src, contract) {
		switch pkg {
		case internal + "host", internal + "win", internal + "macos", internal + "linux", internal + "adb", "os/exec":
			return true
		case "os":
			return slices.Contains([]string{"StartProcess", "Kill", "Signal", "Create", "OpenFile", "WriteFile", "Rename", "Remove", "RemoveAll", "Truncate"}, name)
		}
	}
	switch pkg {
	case internal + "host", internal + "win", internal + "macos", internal + "linux":
		return strings.HasPrefix(name, "Start") && name != "StartedAt" || strings.HasPrefix(name, "Launch") ||
			strings.HasPrefix(name, "Kill") || strings.HasPrefix(name, "Spawn") ||
			strings.Contains(name, "Window") || slices.Contains([]string{"Wait", "WaitExitOrCancel", "WaitProcessExit", "Alive", "FindProcess", "ProcessIdentity", "ListProcesses", "ListProcessesMatching", "RunBound", "SetVisible", "OpenGenerationStore", "MoveFileReplaceThrough"}, name)
	case internal + "adb":
		return slices.Contains([]string{"Run", "Shell", "OpenBinaryShell", "EnsureServer", "RestartServer", "Register",
			"NextSession", "Sync", "EmuKill", "GuestID", "Ready", "EnsureScriptServer", "ShareWithScriptServer"}, name)
	case internal + "windowrec", internal + "posix/generation", internal + "uiwindow":
		return true
	case "os/exec":
		return name == "Command" || name == "CommandContext" || name == "Start" || name == "Run" || name == "Output" || name == "CombinedOutput"
	case internal + "update":
		return slices.Contains([]string{"Install", "InstallHandoff", "Prepare", "PrepareHandoff", "Recover", "BeginHandoff", "TakeHandoff", "SaveHandoff", "CancelHandoff", "RecordManagerFailure", "RefreshUpdaterRequirement"}, name)
	case internal + "avd":
		return slices.Contains([]string{"Create", "Delete", "Update", "WriteIni", "RegisterCopy"}, name)
	case internal + "root":
		return slices.Contains([]string{"ReleaseNextLease", "PrepareNextHome", "WithProgram"}, name) ||
			strings.HasPrefix(name, "Edit") || strings.HasPrefix(name, "Update") && name != "UpdateLockPath" || strings.HasPrefix(name, "Remove") || strings.HasPrefix(name, "Write")
	case "os":
		return name == "StartProcess" || name == "Kill" || name == "Signal"
	}
	return strings.HasPrefix(pkg, internal+"emu/") && pkg != contract
}
