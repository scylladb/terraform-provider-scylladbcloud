package provider

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/xfail"
)

// A ResourceData.Set error tells that the value or the attribute name does
// not agree with the schema. Code that discards it saves a wrong state with
// no message.
func TestStateSetErrorsAreChecked(t *testing.T) {
	t.Parallel()
	xfail.Run(t, "CLOUD-5785", func(t *xfail.T) {
		fset := token.NewFileSet()
		err := filepath.WalkDir(".", func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			for _, pos := range discardedStateSets(f) {
				t.Errorf("%s: the error of ResourceData.Set is discarded", fset.Position(pos))
			}
			return nil
		})
		if err != nil {
			t.T.Fatal(err)
		}
	})
}

// discardedStateSets returns the calls to Set on a *schema.ResourceData
// parameter and to schemautils.Set whose result is discarded, as a
// statement or into "_".
func discardedStateSets(f *ast.File) []token.Pos {
	var found []token.Pos
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		params := resourceDataParams(fn)
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			var call ast.Expr
			switch s := n.(type) {
			case *ast.ExprStmt:
				call = s.X
			case *ast.AssignStmt:
				if len(s.Rhs) == 1 && isBlank(s.Lhs) {
					call = s.Rhs[0]
				}
			}
			if isStateSet(call, params) {
				found = append(found, call.Pos())
			}
			return true
		})
	}
	return found
}

// resourceDataParams returns the names of the *schema.ResourceData
// parameters of fn and of the function literals in it.
func resourceDataParams(fn *ast.FuncDecl) map[string]bool {
	names := map[string]bool{}
	add := func(ft *ast.FuncType) {
		for _, field := range ft.Params.List {
			star, ok := field.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			sel, ok := star.X.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "ResourceData" {
				continue
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "schema" {
				continue
			}
			for _, n := range field.Names {
				names[n.Name] = true
			}
		}
	}
	add(fn.Type)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			add(lit.Type)
		}
		return true
	})
	return names
}

func isBlank(exprs []ast.Expr) bool {
	for _, e := range exprs {
		if id, ok := e.(*ast.Ident); !ok || id.Name != "_" {
			return false
		}
	}
	return true
}

func isStateSet(e ast.Expr, params map[string]bool) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Set" {
		return false
	}
	recv, ok := sel.X.(*ast.Ident)
	return ok && (params[recv.Name] || recv.Name == "schemautils")
}
