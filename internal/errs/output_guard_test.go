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

func TestNoRawOutputInMessages(t *testing.T) {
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
		for n := range ast.Preorder(file) {
			if call, ok := n.(*ast.CallExpr); ok && messageContainsOutput(call) {
				t.Errorf("%s: move raw output to WithOutput", fset.Position(call.Pos()))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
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
