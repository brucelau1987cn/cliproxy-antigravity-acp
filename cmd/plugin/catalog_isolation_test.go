package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"testing"
)

// Public provider registration uses the filtered catalog. It must never replace
// the authenticated discovery snapshot used to re-enable blocked models.
func TestPublicModelRegistrationCannotOverwriteDiscovery(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", raw, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		branch, ok := n.(*ast.CaseClause)
		if !ok {
			return true
		}
		public := false
		for _, v := range branch.List {
			if s, ok := v.(*ast.BasicLit); ok && (s.Value == `"model.static"` || s.Value == `"model.for_auth"`) {
				public = true
			}
		}
		if !public {
			return true
		}
		ast.Inspect(branch, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := call.Fun.(*ast.Ident)
			if ok && id.Name == "rememberCatalog" {
				t.Error("filtered public catalog can overwrite unfiltered model editor")
			}
			return true
		})
		return false
	})
}
