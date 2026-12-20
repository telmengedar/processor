package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"
	"time"
)

func TestTheCondensePassGivesItsModelAThirtyMinuteSilenceBound(t *testing.T) {
	if condenseSilenceBound != 30*time.Minute {
		t.Fatalf("condenseSilenceBound = %v, want 30m", condenseSilenceBound)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if f, isIdent := call.Fun.(*ast.Ident); !isIdent || f.Name != "newModel" {
			return true
		}
		for _, arg := range call.Args {
			args = append(args, types.ExprString(arg))
		}
		return false
	})
	if len(args) != 3 || args[2] != "condenseSilenceBound" {
		t.Fatalf("run builds its model with newModel(%v): the pass would not carry the 30m silence bound", args)
	}
}
