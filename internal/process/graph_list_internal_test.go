package process

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
)

type listFake struct {
	graphApplyFake
	calls int
	scope GraphReadScope
	fail  bool
	large bool
}

func (g *listFake) ListGraph(_ context.Context, s GraphReadScope, q GraphListQuery) (GraphListResult, error) {
	g.calls++
	g.scope = s
	content := "body"
	if g.large {
		content = strings.Repeat("x", 1024)
	}
	result := GraphListResult{Nodes: []GraphListNode{{ID: 1, Type: q.Type, Content: content}}, Count: 1}
	if g.fail {
		return result, fmt.Errorf("synthetic incomplete read")
	}
	return result, nil
}

func TestGraphListScopeAndImmutableAuthority(t *testing.T) {
	g := &listFake{}
	e := Engine{Graph: g}
	tool := Tool{Builtin: "graphList", GraphRead: &GraphReadScope{Root: 7, MaxNodes: 9}}
	for _, field := range []string{"root", "maxNodes", "continue", "pageSize", "resultBytes", "GraphListResultBytesCeiling", "ceiling"} {
		result := e.toolV2(context.Background(), tool, map[string]any{"query": map[string]any{"type": "fact", field: 8}}, &transportRuntime{}, nil, nil).(map[string]any)
		if result["ok"] != false || g.calls != 0 {
			t.Fatalf("override reached reader: %+v", result)
		}
	}
	for _, field := range []string{"name", "linkedTo", "path", "includeEdges"} {
		r := e.toolV2(context.Background(), tool, map[string]any{"query": map[string]any{"type": "fact", field: nil}}, &transportRuntime{}, nil, nil).(map[string]any)
		if r["ok"] != false || g.calls != 0 {
			t.Fatal("null query field reached reader")
		}
	}
	result := e.toolV2(context.Background(), tool, map[string]any{"query": map[string]any{"type": "fact"}}, &transportRuntime{bound: math.MaxInt}, nil, nil).(map[string]any)
	if result["ok"] != true || g.calls != 1 || g.scope.Root != 7 || g.scope.MaxNodes != 9 {
		t.Fatalf("%+v scope=%+v", result, g.scope)
	}
}

func TestGraphListReadOnlyAndFailureIsolation(t *testing.T) {
	for _, mode := range []string{"failure", "budget"} {
		t.Run(mode, func(t *testing.T) {
			g := &listFake{fail: mode == "failure", large: mode == "budget"}
			e := Engine{Graph: g}
			r := &transportRuntime{bound: 128}
			tool := Tool{Builtin: "graphList", GraphRead: &GraphReadScope{Root: 7, MaxNodes: 9}}
			result := e.toolV2(context.Background(), tool, map[string]any{"query": map[string]any{"type": "fact"}}, r, nil, nil).(map[string]any)
			if result["ok"] != false || result["value"] != nil || r.graphUnresolved {
				t.Fatalf("partial result or write coupling: %+v", result)
			}
			if _, err := v2Path(result, "value.nodes"); err == nil {
				t.Fatal("failed rows available downstream")
			}
		})
	}
}
