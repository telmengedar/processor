package process_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestLoadRefusesToolWithRetiredOrMissingImplementation(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, field string
		change      func(map[string]any)
	}{
		{"python field", "python", func(tool map[string]any) { tool["python"] = "print('{}')" }},
		{"neither builtin nor code", "", func(tool map[string]any) { delete(tool, "builtin") }},
	} {
		for _, version := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s version %d", c.name, version), func(t *testing.T) {
				t.Parallel()
				build := func(change func(map[string]any)) process.Blueprint {
					tool := map[string]any{"version": version, "name": "passthrough", "description": "Pass supplied text through.", "schema": process.Schema{Type: "object", AdditionalProperties: true}, "builtin": "select"}
					change(tool)
					b := process.SelectExample()
					b.Version = version
					b.Nodes[0].Body = tool
					step := map[string]any{"version": version, "key": "transform", "kind": "action", "input": map[string]any{"reply": "x"}}
					if version == 1 {
						step["tool"] = map[string]any{"nodeRef": "passthrough"}
					} else {
						b.Edges = append(b.Edges, process.DraftEdge{From: "passthrough", To: "transform", Role: "tool"})
					}
					b.Nodes[1].Body = step
					b.Nodes[2].Body = process.Step{Version: version, Key: "return_reply", Kind: "return", Output: map[string]any{"reply": "x"}}
					return b
				}
				if _, err := process.Import(context.Background(), newGraph(), build(func(map[string]any) {})); err != nil {
					t.Fatalf("control tool did not import: %v", err)
				}
				_, err := process.Import(context.Background(), newGraph(), build(c.change))
				var refusal *process.Error
				if !errors.As(err, &refusal) || refusal.Code != "invalid_definition" {
					t.Fatalf("tool was not refused as invalid_definition: %v", err)
				}
				if where, _ := refusal.Location(); where.Field != c.field {
					t.Fatalf("refusal names field %q, want %q", where.Field, c.field)
				}
			})
		}
	}
}
