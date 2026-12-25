package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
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
			names = append(names, types.ExprString(arg))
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
	if len(api) != 5 || len(legacy) < 3 || len(drain) != 7 {
		t.Fatalf("scenario broken: workflowapi.New takes %v, NewHandlerWithRuns takes %v and serveAndDrain takes %v", api, legacy, drain)
	}
	if api[2] == "" || drain[3] != api[2] || legacy[2] != api[2] {
		t.Fatalf("serveAndDrain drains %q, the workflow routes record into %q and /process-runs into %q: records queued at shutdown would be lost", drain[3], api[2], legacy[2])
	}
}

func callArguments(t *testing.T, fn *ast.FuncDecl, pkg, callee string) []string {
	t.Helper()
	var args []string
	found := false
	ast.Inspect(fn, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != callee {
			return true
		}
		if x, isIdent := selector.X.(*ast.Ident); !isIdent || x.Name != pkg {
			return true
		}
		found = true
		for _, arg := range call.Args {
			args = append(args, types.ExprString(arg))
		}
		return false
	})
	if !found {
		t.Fatalf("scenario broken: run does not call %s.%s", pkg, callee)
	}
	return args
}

func literalFields(t *testing.T, fn *ast.FuncDecl, pkg, typeName string) map[string]string {
	t.Helper()
	fields := map[string]string{}
	found := false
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
		found = true
		for _, element := range literal.Elts {
			if pair, isPair := element.(*ast.KeyValueExpr); isPair {
				fields[types.ExprString(pair.Key)] = types.ExprString(pair.Value)
			}
		}
		return false
	})
	if !found {
		t.Fatalf("scenario broken: run builds no %s.%s literal", pkg, typeName)
	}
	return fields
}

func TestRunGivesTheEngineTheConfiguredRunBoundAndContextCeiling(t *testing.T) {
	fields := literalFields(t, runFunc(t), "process", "Engine")
	if fields["RunBound"] != "limits.RunBound" || fields["ContextBytes"] != "limits.ContextBytes" {
		t.Fatalf("the engine is built with RunBound=%q and ContextBytes=%q: a configured run deadline or judgement ceiling would never reach the service", fields["RunBound"], fields["ContextBytes"])
	}
}

func TestRunBuildsTheJudgementModelWithTheConfiguredTimeout(t *testing.T) {
	args := callArguments(t, runFunc(t), "ports", "Model")
	if len(args) != 3 || args[2] != "limits.ModelTimeout" {
		t.Fatalf("ports.Model takes %v: a configured model timeout would never reach the model client", args)
	}
}

func TestRunPricesTheAffordabilityReportAtTheConfiguredModelTimeout(t *testing.T) {
	args := callArguments(t, runFunc(t), "ports", "Affordability")
	if len(args) != 4 || args[3] != "limits.ModelTimeout" {
		t.Fatalf("ports.Affordability takes %v: the boot report would price a silence bound that is not in force", args)
	}
}

func TestRunTellsTheAffordabilityReportWhetherTheJudgementModelIsProfiled(t *testing.T) {
	args := callArguments(t, runFunc(t), "ports", "StateAffordability")
	if len(args) != 4 || args[3] != "modelCfg.OpenAIProfile != nil" {
		t.Fatalf("ports.StateAffordability takes %v: a profiled model would be reported as one whose bound is a silence", args)
	}
}

func TestRunDrainsAtShutdownWithTheConfiguredGrace(t *testing.T) {
	drain := argumentNames(t, runFunc(t), "", "serveAndDrain")
	if len(drain) != 7 || drain[5] != "limits.ShutdownGrace" {
		t.Fatalf("serveAndDrain takes %v: a configured shutdown grace would never reach the servers", drain)
	}
	task := argumentNames(t, runFunc(t), "", "drainTask")
	if len(task) != 4 || task[3] != "limits.ShutdownGrace" {
		t.Fatalf("drainTask takes %v: a configured shutdown grace would never bound the wait for a task's receipt", task)
	}
}

func TestRunKeepsEveryPinnedSystemProcessOutOfTheOrdinaryList(t *testing.T) {
	var pins []string
	ast.Inspect(runFunc(t), func(node ast.Node) bool {
		assign, ok := node.(*ast.AssignStmt)
		if !ok || types.ExprString(assign.Lhs[0]) != "reader.OperatorPins" {
			return true
		}
		if literal, isLiteral := assign.Rhs[0].(*ast.CompositeLit); isLiteral {
			for _, element := range literal.Elts {
				pins = append(pins, types.ExprString(element))
			}
		}
		return false
	})
	if !slices.Equal(pins, []string{"operatorProfile.Operator.ID", "operatorProfile.Generator.ID", "operatorProfile.ToolGenerator.ID"}) {
		t.Fatalf("the Reader hides %v: a pinned system process would be listed", pins)
	}
}
