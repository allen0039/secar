package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestAllowLongRequestScopeLimitedToUploadHandlers(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			found := false
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				identifier, ok := call.Fun.(*ast.Ident)
				if ok && identifier.Name == "allowLongRequest" {
					found = true
					return false
				}
				return true
			})
			if found {
				got = append(got, function.Name.Name)
			}
		}
	}
	sort.Strings(got)
	want := []string{"importExchange", "uploadExchange", "uploadImport", "uploadResourceImport"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("allowLongRequest callers = %v, want %v", got, want)
	}
}
