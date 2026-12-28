package process

import (
	"context"
	"encoding/json"
	"github.com/telmengedar/processor/internal/loop"
	"slices"
	"strings"
	"testing"
)

func TestV2RecallBoundedAdmissionDoesNotExposeExcludedIDs(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 9, Content: strings.Repeat("excluded", 10000)}}
	for i := 0; i < 8; i++ {
		rows = append(rows, loop.Candidate{ID: int64(100 + i), Content: "admitted"})
	}
	result, err := boundedRecall(rows, 4096)
	if err != nil {
		t.Fatal(err)
	}
	ids := exposedNodeIDs(result)
	if slices.Contains(ids, 9) || !slices.Contains(ids, 100) || len(ids) != 8 {
		t.Fatalf("aggregate counters granted excluded authority: %v", ids)
	}
	for _, tc := range []struct {
		id   int
		code string
	}{{9, "tool_input"}, {100, "tool_unavailable"}} {
		result := (&Engine{}).toolV2(context.Background(), Tool{Builtin: "memorize"}, map[string]any{"text": "synthetic", "about": tc.id}, &transportRuntime{}, ids, nil).(map[string]any)
		if result["ok"] != false || result["error"].(*Error).Code != tc.code {
			t.Fatalf("about authorization changed: %v", result)
		}
	}
	for _, id := range ids {
		if id < 100 || id > 107 {
			t.Fatalf("noncandidate authority granted: %d", id)
		}
	}
}

func TestV2RecallBoundedContextCeilingEquality(t *testing.T) {
	t.Parallel()
	result, err := boundedRecall([]loop.Candidate{{ID: 91, Content: "whole-memory"}}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	runtime := &transportRuntime{data: map[string]any{"memory": result["value"], "padding": ""}, bound: boundaryBytes}
	step := Step{Prompt: "Inspect memory.", Context: []ContextItem{{Key: "memory", Value: map[string]any{"source": "transport", "path": "memory"}, Required: true}}}
	messages, _, _, err := v2Messages(step, nil, nil, nil, runtime)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		t.Fatal(err)
	}
	size := len(encoded) + transportBytes(runtime.data)
	runtime.data["padding"] = strings.Repeat("x", boundaryBytes-size)
	messages, admissions, _, err := v2Messages(step, nil, nil, nil, runtime)
	if err != nil || len(messages) != 2 || !admissions[0].Included {
		t.Fatalf("exact ceiling rejected: %v", err)
	}
	encoded, err = json.Marshal(messages)
	if err != nil || len(encoded)+transportBytes(runtime.data) != boundaryBytes {
		t.Fatalf("fixture not at exact ceiling: %v", err)
	}
	runtime.data["padding"] = runtime.data["padding"].(string) + "x"
	_, _, _, err = v2Messages(step, nil, nil, nil, runtime)
	if err == nil || err.(*Error).Code != "context_bound" {
		t.Fatalf("one byte over ceiling accepted: %v", err)
	}
}
