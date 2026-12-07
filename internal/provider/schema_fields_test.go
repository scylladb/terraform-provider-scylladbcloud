package provider

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
)

// TestFieldsReplaceOrUpdate checks that providertest.CheckInPlaceFields runs
// for each resource that has a field without ForceNew, and that each field in
// providertest.BrokenFields is a field without ForceNew.
func TestFieldsReplaceOrUpdate(t *testing.T) {
	t.Parallel()

	resources := New(context.Background()).ResourcesMap
	checked := checkedResources(t)
	for _, name := range slices.Sorted(maps.Keys(providertest.BrokenFields)) {
		if resources[name] == nil {
			t.Errorf("%s is not a resource. Remove it from BrokenFields", name)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(resources)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			updatable := providertest.UpdatableFields(resources[name].Schema, "")
			if len(updatable) > 0 && !checked[name] {
				t.Errorf("the fields %v are not ForceNew, and no unit test calls "+
					"providertest.CheckInPlaceFields(t, %q, ...). Add one", updatable, name)
			}
			for _, field := range providertest.BrokenFields[name] {
				if !slices.Contains(updatable, field) {
					t.Errorf("%q is ForceNew or not a field the user can set. Remove it from BrokenFields", field)
				}
			}
		})
	}
}

// checkedResources returns the resource names that the unit tests in
// internal/provider/*/ give to providertest.CheckInPlaceFields. The call must
// be a statement in the body of a test function that does not skip. It must
// give the constructor that ResourcesMap has for the name.
func checkedResources(t *testing.T) map[string]bool {
	t.Helper()
	constructors := resourceConstructors(t)
	files, err := filepath.Glob(filepath.Join("*", "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, path := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if hasBuildTag(f) {
			continue
		}

		accepted := map[*ast.CallExpr]bool{}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || skips(fn) {
				continue
			}
			for _, stmt := range fn.Body.List {
				if s, ok := stmt.(*ast.ExprStmt); ok {
					if call, ok := s.X.(*ast.CallExpr); ok {
						accepted[call] = true
					}
				}
			}
		}

		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || selector(call.Fun) != "providertest.CheckInPlaceFields" {
				return true
			}
			if !accepted[call] || len(call.Args) < 3 {
				t.Errorf("%s: call CheckInPlaceFields as a statement in the body of a test function that does not skip",
					fset.Position(call.Pos()))
				return true
			}
			lit, ok := call.Args[1].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Errorf("%s: give the resource name to CheckInPlaceFields as a string literal", fset.Position(call.Pos()))
				return true
			}
			name, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			want := constructors[name]
			got := ""
			if arg, ok := call.Args[2].(*ast.CallExpr); ok {
				if fn, ok := arg.Fun.(*ast.Ident); ok {
					got = filepath.Dir(path) + "." + fn.Name
				}
			}
			if got != want {
				t.Errorf("%s: CheckInPlaceFields gets %q, but not %s()", fset.Position(call.Pos()), name, want)
				return true
			}
			out[name] = true
			return true
		})
	}
	return out
}

// skips reports whether fn calls Skip, SkipNow or Skipf.
func skips(fn *ast.FuncDecl) bool {
	found := false
	ast.Inspect(fn, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && slices.Contains([]string{"Skip", "SkipNow", "Skipf"}, sel.Sel.Name) {
				found = true
			}
		}
		return !found
	})
	return found
}

// resourceConstructors returns the constructor, as "package.Function", of
// each resource in the ResourcesMap of provider.go.
func resourceConstructors(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "provider.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != "ResourcesMap" {
			return true
		}
		lit, ok := kv.Value.(*ast.CompositeLit)
		if !ok {
			t.Fatal(`provider.go: ResourcesMap is not a map literal`)
		}
		for _, elt := range lit.Elts {
			entry, _ := elt.(*ast.KeyValueExpr)
			var key *ast.BasicLit
			var value *ast.CallExpr
			if entry != nil {
				key, _ = entry.Key.(*ast.BasicLit)
				value, _ = entry.Value.(*ast.CallExpr)
			}
			if key == nil || key.Kind != token.STRING || value == nil || selector(value.Fun) == "" {
				t.Fatalf(`provider.go: a ResourcesMap entry is not "name": pkg.Func()`)
			}
			name, err := strconv.Unquote(key.Value)
			if err != nil {
				t.Fatal(err)
			}
			out[name] = selector(value.Fun)
		}
		return false
	})
	if len(out) == 0 {
		t.Fatal("provider.go has no ResourcesMap")
	}
	return out
}

// selector returns "x.Sel" for the expression x.Sel, else "".
func selector(e ast.Expr) string {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}
	return x.Name + "." + sel.Sel.Name
}

func hasBuildTag(f *ast.File) bool {
	for _, g := range f.Comments {
		if g.Pos() >= f.Package {
			break
		}
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:build") {
				return true
			}
		}
	}
	return false
}
