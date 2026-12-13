package process

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

func TestExplicitSelectCarrierTaskForwarding(t *testing.T) {
	schema := json.RawMessage(`{"type":"object"}`)
	calls := 0
	m := taskModel{profile: OperatorProfile{Thinking: completion.BoolThinking(false)}, Model: completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		if !reflect.DeepEqual(r.ResponseSchema, schema) || r.Thinking != completion.BoolThinking(false) || len(r.Messages) != 1 || r.Messages[0].Content != "unchanged" || len(r.Tools) != 1 {
			t.Fatal("wrapper stripped carrier or changed input")
		}
		return completion.Result{Structured: json.RawMessage(`{}`)}, nil
	})}
	result, err := m.Complete(context.Background(), completion.Request{ResponseSchema: schema, Messages: []completion.Message{{Role: "user", Content: "unchanged"}}, Tools: []completion.Tool{{Name: "bound"}}})
	if err != nil || calls != 1 || string(result.Structured) != "{}" || result.Text != "" {
		t.Fatalf("forwarding result=%+v err=%v", result, err)
	}
}

func TestExplicitSelectCarrierIdentity(t *testing.T) {
	s := &Snapshot{Tools: map[int64]Tool{505: {Name: "bound", Builtin: "select", Schema: Schema{Type: "object", Properties: map[string]Schema{"value": {Type: "string"}}, Required: []string{"value"}}}}}
	value, selected, err := decision(s, Step{DecisionMode: "select-schema", Tools: []int64{505}}, 77, completion.Result{Structured: json.RawMessage(`{"value":"data"}`)})
	if err != nil || selected == nil || selected.ToolID != 505 || selected.Call.Name != "bound" || selected.Call.ID == "" || selected.Text != "" || !reflect.DeepEqual(selected.Allowed, []int64{505}) || !reflect.DeepEqual(value, map[string]any{"kind": "tool", "toolId": int64(505), "args": map[string]any{"value": "data"}}) {
		t.Fatalf("selection changed: value=%v selected=%+v err=%v", value, selected, err)
	}
}
