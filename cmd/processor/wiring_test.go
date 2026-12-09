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

func runFunc(t *testing.T) *ast.FuncDecl {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "run" {
			return fn
		}
	}
	t.Fatal("scenario broken: main.go has no run function")
	return nil
}

func fieldNames(t *testing.T, fn *ast.FuncDecl, pkg, typeName string) map[string]string {
	t.Helper()
	fields := map[string]string{}
	ast.Inspect(fn, func(node ast.Node) bool {
		literal, ok := node.(*ast.CompositeLit)
		if !ok {
			return true
		}
		selector, ok := literal.Type.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != typeName {
			return true
		}
		if x, isIdent := selector.X.(*ast.Ident); !isIdent || x.Name != pkg {
			return true
		}
		for _, element := range literal.Elts {
			pair, isPair := element.(*ast.KeyValueExpr)
			if !isPair {
				continue
			}
			if ident, isIdent := pair.Value.(*ast.Ident); isIdent {
				fields[pair.Key.(*ast.Ident).Name] = ident.Name
			}
		}
		return false
	})
	return fields
}

func TestRunReadsListsAndWritesLoopsThroughTheSameGraphClientTheReaderLoadsRevisionsThrough(t *testing.T) {
	run := runFunc(t)
	reader := fieldNames(t, run, "workflow", "Reader")
	loops := argumentNames(t, run, "workflow", "NewLoops")
	if len(reader) != 2 || len(loops) != 3 {
		t.Fatalf("scenario broken: the Reader is built from %v and workflow.NewLoops takes %v", reader, loops)
	}
	if reader["Graph"] == "" || reader["Lister"] != reader["Graph"] || loops[0] != reader["Graph"] {
		t.Fatalf("the Reader loads through %q and lists through %q while the loop service writes through %q: a second client would read another graph than the one the service writes", reader["Graph"], reader["Lister"], loops[0])
	}
}

func TestRunDrainsTheSameRunStoreBothRunRoutesRecordInto(t *testing.T) {
	run := runFunc(t)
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
