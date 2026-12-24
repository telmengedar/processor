package process

import (
	"context"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

func dispatcherSchema(selection Schema) Schema {
	return objectSchema(map[string]Schema{"selection": selection, "capability": {Type: "string"}}, "selection", "capability")
}

func dispatcherTool(schema Schema) Tool {
	return Tool{Version: 2, Name: "execute_selected_tool", Description: "Execute offered tool", Builtin: "execute_selected_tool", Schema: schema}
}

func selectTool() Tool {
	return Tool{Version: 2, Name: "select", Description: "Submit typed data", Builtin: "select", Schema: unrestrictedObject()}
}

func dispatchingBlueprint(schema Schema) Blueprint {
	b := generatedFixtureBlueprint()
	b.Entry = "pick"
	b.Nodes = append(b.Nodes,
		DraftNode{Symbol: "pick", Type: "process-step", Name: "pick", Body: Step{Version: 2, Key: "pick", Kind: "judgement", Input: map[string]any{"task": argument("task")}, Exports: map[string]any{"selection": selectedResult(), "capability": observed("capability")}}},
		DraftNode{Symbol: "pick_prompt", Type: "process-prompt-template", Name: "pick_prompt", Body: "Select the supplied data."},
		DraftNode{Symbol: "select_tool", Type: "process-tool", Name: "select", Body: selectTool()},
		DraftNode{Symbol: "dispatch_tool", Type: "process-tool", Name: "dispatch_tool", Body: dispatcherTool(schema)},
		DraftNode{Symbol: "dispatch", Type: "process-step", Name: "dispatch", Body: Step{Version: 2, Key: "dispatch", Kind: "action", Input: map[string]any{"selection": carried("selection"), "capability": carried("capability")}}})
	b.Edges = append(b.Edges,
		DraftEdge{From: "pick_prompt", To: "pick", Role: "prompt"},
		DraftEdge{From: "select_tool", To: "pick", Role: "tool"},
		DraftEdge{From: "dispatch_tool", To: "dispatch", Role: "tool"},
		DraftEdge{From: "pick", To: "dispatch", Default: true},
		DraftEdge{From: "dispatch", To: "summarize", Default: true})
	return b
}

func TestAdmitRequiresADispatcherThatAcceptsASelection(t *testing.T) {
	t.Parallel()
	declaring := func(change func(*Schema)) Schema {
		selection := objectSchema(map[string]Schema{"kind": {Type: "string"}, "toolId": {Type: "integer"}, "args": {Type: "object", AdditionalProperties: true}}, "kind", "toolId", "args")
		change(&selection)
		return dispatcherSchema(selection)
	}
	open := dispatcherSchema(unrestrictedObject())
	anything := unrestrictedObject()
	for _, test := range []struct {
		name      string
		catalogue Schema
		schema    Schema
		admitted  bool
	}{
		{"open selection", open, open, true},
		{"closed selection declaring all three keys", open, declaring(func(*Schema) {}), true},
		{"arguments declared with required properties", open, declaring(func(s *Schema) {
			s.Properties["args"] = objectSchema(map[string]Schema{"query": {Type: "string"}}, "query")
		}), true},
		{"selection left undeclared by an open dispatcher", anything, anything, true},
		{"closed selection without properties", open, dispatcherSchema(Schema{Type: "object"}), false},
		{"closed selection missing one key", open, declaring(func(s *Schema) {
			delete(s.Properties, "toolId")
			s.Required = []string{"kind", "args"}
		}), false},
		{"selection requiring a key no selection has", open, declaring(func(s *Schema) {
			s.Properties["name"] = Schema{Type: "string"}
			s.Required = append(s.Required, "name")
		}), false},
		{"tool id declared as text", open, declaring(func(s *Schema) { s.Properties["toolId"] = Schema{Type: "string"} }), false},
		{"arguments declared as text", open, declaring(func(s *Schema) { s.Properties["args"] = Schema{Type: "string"} }), false},
		{"selection left undeclared by a closed dispatcher", objectSchema(nil), objectSchema(nil), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o := &Operator{Profile: OperatorProfile{Thinking: completion.NamedThinking("medium"), Catalogue: []Tool{selectTool(), dispatcherTool(test.catalogue)}}}
			_, _, err := o.admit(context.Background(), dispatchingBlueprint(test.schema))
			if test.admitted {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if refused := asError(err, ""); err == nil || refused.Code != "invalid_proposal" || refused.Message != "dispatcher selection schema must accept kind, toolId and args" {
				t.Fatalf("refusal=%v", err)
			}
		})
	}
}
