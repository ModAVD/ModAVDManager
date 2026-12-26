package errs

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Retire entries as callers migrate to WithOutput. Counts also prevent
// introducing a second offending call in an already listed function.
var legacyOutputCalls = map[string]int{
	"emu/appproxy/appproxy.go:put":                      1,
	"emu/appproxy/appproxy.go:ensureDaemon":             1,
	"emu/appproxy/appproxy.go:suError":                  1,
	"emu/approot/app_root_guest.go:managerPresent":      2,
	"emu/approot/app_root_guest.go:installAppRoot":      1,
	"emu/approot/app_root_guest.go:installManagerAPK":   2,
	"emu/approot/app_root_guest.go:removeAppRoot":       2,
	"emu/bridge/backing_service.go:Rebase":              1,
	"emu/clonetree/copy.go:Copy":                        2,
	"emu/clonetree/plan.go:cloneQemuImgInfo":            1,
	"emu/disk/datagrow_next.go:prepareNextCopy":         1,
	"emu/disk/disk.go:Trim":                             1,
	"emu/disk/disk.go:ParseQemuImgCheck":                1,
	"emu/disk/disk.go:qemuImgInfo":                      1,
	"emu/disk/disk.go:verifyNextBacking":                1,
	"emu/disk/disk.go:compareEqual":                     1,
	"emu/disk/disk.go:rewriteDataDisk":                  1,
	"emu/disk/key_overlay.go:run":                       1,
	"emu/gameimport/game_import.go:copyAPKs":            1,
	"emu/gameimport/game_import_device.go:appRunning":   1,
	"emu/guesttune/gles32.go:RunScript":                 3,
	"emu/guesttune/orientation.go:ApplyUserRotation":    1,
	"emu/installerx/install.go:Install":                 2,
	"emu/instancearchive/archive.go:cmd":                1,
	"emu/ksu/digitalis_play.go:Probe":                   1,
	"emu/ksu/kernelsu.go:RunKernelSUGuestDataCheck":     1,
	"emu/ksu/kernelsu.go:RunKernelSUGuestInstall":       5,
	"emu/ksu/kernelsu.go:RunKernelSUGuestStatus":        1,
	"emu/ksu/kernelsu.go:runKernelSUKernelProbe":        1,
	"emu/ksu/kernelsu.go:RunKernelSUGuestPurge":         2,
	"emu/ksu/kernelsu.go:RunKernelSUGuestModuleInstall": 3,
	"emu/ksu/kernelsu.go:RunKernelSUGuestModuleRemove":  1,
	"emu/ksu/kernelsu.go:ParseModuleList":               1,
	"emu/ksu/kernelsu_next.go:readModule":               1,
	"emu/ksu/kernelsu_next.go:PlayAlias":                1,
	"emu/ksu/kernelsu_next.go:restoreNextModule":        1,
	"emu/ksu/kernelsu_next.go:InstallNextModule":        3,
	"emu/playstore/playstore.go:RunScript":              3,
	"emu/regional/regional.go:RunCommand":               1,
}

func TestNoRawOutputInMessages(t *testing.T) {
	counts := map[string]int{}
	fset := token.NewFileSet()
	err := fs.WalkDir(os.DirFS(".."), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, filepath.Join("..", path), nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			name := "<package>"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				name = fn.Name.Name
			}
			key := path + ":" + name
			for n := range ast.Preorder(decl) {
				call, ok := n.(*ast.CallExpr)
				if !ok || !messageContainsOutput(call) {
					continue
				}
				counts[key]++
				if counts[key] > legacyOutputCalls[key] {
					t.Errorf("%s (%s): move raw output to WithOutput", fset.Position(call.Pos()), key)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range legacyOutputCalls {
		if got := counts[key]; got < want {
			t.Errorf("%s: stale raw output allowance (%d calls left, listed %d)", key, got, want)
		}
	}
}

func messageContainsOutput(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	var first int
	switch pkg.Name + "." + sel.Sel.Name {
	case "errs.New", "errs.Newf":
		first = 1
	case "errs.Wrap":
		first = 2
	case "fmt.Errorf":
		first = 0
	default:
		return false
	}
	// Include concatenation, Sprintf and OrText, but do not follow variables
	// or treat output attached to a wrapped error as message text.
	found := false
	for i, arg := range call.Args {
		if i < first {
			continue
		}
		ast.Inspect(arg, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return !found
			}
			var name string
			switch f := c.Fun.(type) {
			case *ast.Ident:
				name = f.Name
			case *ast.SelectorExpr:
				name = f.Sel.Name
			}
			switch name {
			case "WithOutput":
				return false
			case "Tail", "tail", "LogTail", "logTail", "LogTailFrom", "logTailFrom", "QemuImgFail", "qemuImgFail":
				found = true
			}
			return !found
		})
	}
	return found
}
