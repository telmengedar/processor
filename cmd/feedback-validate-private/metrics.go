package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/process"
)

// readMetric measures the engine's typed result serialization, never HTTP bytes.
// A failed read has no inferred count or size, even if a transport returned data.
type readMetric struct {
	Rows            *int `json:"rows"`
	SerializedBytes *int `json:"serializedBytes"`
	Complete        bool `json:"complete"`
}
type readSpec struct {
	slot  string
	scope process.GraphReadScope
	query process.GraphListQuery
}

func consolidationReads(root, customer int64) []readSpec {
	seed := fmt.Sprintf(`[type:customer,name:"Customer %d"|"Customer %d — %%"]`, customer, customer)
	out := []readSpec{}
	name := "Location reference"
	budget := 1048576
	out = append(out, readSpec{"reference", process.GraphReadScope{Root: root, MaxNodes: 5000, ResultBytes: &budget}, process.GraphListQuery{Type: "location-reference", Name: &name}})
	for i, suffix := range []string{"/[type:fact]", "/[type:job]/[type:fact]", "/[type:campaign]/[type:fact]", "/[type:fact]/[type:feedback]", "/[type:job]/[type:fact]/[type:feedback]", "/[type:campaign]/[type:fact]/[type:feedback]"} {
		slot := []string{"customerFacts", "jobFacts", "campaignFacts", "factFeedback", "jobFactFeedback", "campaignFactFeedback"}[i]
		path := seed + suffix
		kind, max := "fact", 5000
		if i >= 3 {
			kind, max = "feedback", 740
		}
		out = append(out, readSpec{slot, process.GraphReadScope{Root: root, MaxNodes: max, ResultBytes: &budget}, process.GraphListQuery{Type: kind, Path: &path}})
	}
	return out
}
func measuredRead(ctx context.Context, g process.GraphLister, s readSpec) (process.GraphListResult, readMetric, error) {
	empty := process.GraphListResult{}
	fail := func() (process.GraphListResult, readMetric, error) {
		return empty, readMetric{}, fmt.Errorf("read_incomplete")
	}
	result, err := g.ListGraph(ctx, s.scope, s.query)
	if err != nil || result.Count != len(result.Nodes) || len(result.Nodes) > s.scope.MaxNodes || result.Nodes == nil {
		return fail()
	}
	seen := map[int64]bool{}
	for _, n := range result.Nodes {
		if n.ID <= 0 || seen[n.ID] || n.Type != s.query.Type || s.query.Name != nil && n.Name != *s.query.Name {
			return fail()
		}
		seen[n.ID] = true
	}
	raw, err := json.Marshal(result)
	if err != nil || s.scope.ResultBytes == nil || len(raw) > *s.scope.ResultBytes {
		return fail()
	}
	rows, size := len(result.Nodes), len(raw)
	return result, readMetric{Rows: &rows, SerializedBytes: &size, Complete: true}, nil
}
