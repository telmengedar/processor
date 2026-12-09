package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func argumentNames(t *testing.T, fn *ast.FuncDecl, pkg, callee string) []string {
	t.Helper()
	var names []string
	ast.Inspect(fn, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch f := call.Fun.(type) {
		case *ast.Ident:
			if pkg != "" || f.Name != callee {
				return true
			}
		case *ast.SelectorExpr:
			if x, isIdent := f.X.(*ast.Ident); !isIdent || x.Name != pkg || f.Sel.Name != callee {
				return true
			}
		}
		for _, arg := range call.Args {
			if ident, isIdent := arg.(*ast.Ident); isIdent {
				names = append(names, ident.Name)
			} else {
				names = append(names, "")
			}
		}
		return false
	})
	return names
}

func TestRunDrainsTheSameRunStoreBothRunRoutesRecordInto(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var run *ast.FuncDecl
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "run" {
			run = fn
		}
	}
	if run == nil {
		t.Fatal("scenario broken: main.go has no run function")
	}
	api := argumentNames(t, run, "workflowapi", "New")
	legacy := argumentNames(t, run, "server", "NewHandlerWithRuns")
	drain := argumentNames(t, run, "", "serveAndDrain")
	if len(api) != 5 || len(legacy) < 3 || len(drain) != 5 {
		t.Fatalf("scenario broken: workflowapi.New takes %v, NewHandlerWithRuns takes %v and serveAndDrain takes %v", api, legacy, drain)
	}
	if api[2] == "" || drain[3] != api[2] || legacy[2] != api[2] {
		t.Fatalf("serveAndDrain drains %q, the workflow routes record into %q and /process-runs into %q: records queued at shutdown would be lost", drain[3], api[2], legacy[2])
	}
}
