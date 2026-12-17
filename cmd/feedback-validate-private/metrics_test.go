package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/telmengedar/processor/internal/process"
	"testing"
)

type listing struct {
	result process.GraphListResult
	err    error
}

func (g listing) ListGraph(context.Context, process.GraphReadScope, process.GraphListQuery) (process.GraphListResult, error) {
	return g.result, g.err
}
func TestExactMetrics(t *testing.T) {
	specs := consolidationReads(7, 8)
	if len(specs) != 7 || specs[0].query.Name == nil || *specs[0].query.Name != "Location reference" {
		t.Fatal("wrong queries")
	}
	for i, s := range specs {
		if s.scope.MaxNodes != 5000 && i < 4 || s.scope.MaxNodes != 740 && i >= 4 {
			t.Fatal("wrong row bound")
		}
	}
	result := process.GraphListResult{Nodes: []process.GraphListNode{{ID: 1, Type: "fact", Name: "<é\u2028>", Content: "sentinel"}}, Count: 1}
	_, m, e := measuredRead(context.Background(), listing{result: result}, specs[1])
	raw, _ := json.Marshal(result)
	if e != nil || !m.Complete || *m.SerializedBytes != len(raw) || *m.Rows != 1 {
		t.Fatal("native serialization differs")
	}
	for _, g := range []listing{{result: result, err: errors.New("private sentinel")}, {result: process.GraphListResult{Nodes: result.Nodes, Count: 0}}, {result: process.GraphListResult{Nodes: append(result.Nodes, result.Nodes...), Count: 2}}} {
		_, m, e = measuredRead(context.Background(), g, specs[1])
		if e == nil || m.Complete || m.Rows != nil || m.SerializedBytes != nil {
			t.Fatal("incomplete accepted")
		}
	}
	_, m, e = measuredRead(context.Background(), listing{result: process.GraphListResult{Nodes: []process.GraphListNode{}, Count: 0}}, specs[1])
	if e != nil || !m.Complete || *m.Rows != 0 {
		t.Fatal("complete empty rejected")
	}
}

func TestR7AndByteRefusals(t *testing.T) {
	spec := consolidationReads(7, 8)[4]
	nodes := make([]process.GraphListNode, 741)
	for i := range nodes {
		nodes[i] = process.GraphListNode{ID: int64(i + 1), Type: "feedback"}
	}
	_, m, err := measuredRead(context.Background(), listing{result: process.GraphListResult{Nodes: nodes, Count: 741}}, spec)
	if err == nil || m.Complete || m.Rows != nil || m.SerializedBytes != nil {
		t.Fatal("741 accepted")
	}
	nodes = nodes[:740]
	result := process.GraphListResult{Nodes: nodes, Count: 740}
	_, m, err = measuredRead(context.Background(), listing{result: result}, spec)
	if err != nil || !m.Complete || *m.Rows != 740 {
		t.Fatal("740 rejected")
	}
	raw, _ := json.Marshal(result)
	bound := len(raw)
	spec.scope.ResultBytes = &bound
	_, m, err = measuredRead(context.Background(), listing{result: result}, spec)
	if err != nil || !m.Complete {
		t.Fatal("byte bound rejected")
	}
	bound--
	_, m, err = measuredRead(context.Background(), listing{result: result}, spec)
	if err == nil || m.Complete || m.SerializedBytes != nil {
		t.Fatal("byte bound+1 accepted")
	}
}
