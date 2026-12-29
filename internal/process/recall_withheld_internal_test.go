package process

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func recalledRound(content string) *selectedCall {
	observed := map[string]any{"ok": true, "value": newRecallRows([]loop.Candidate{{ID: 93, Content: content}})}
	result, _ := json.Marshal(observed)
	return &selectedCall{Call: completion.Call{ID: "c", Name: "recall", Arguments: json.RawMessage(`{"query":"q"}`)}, observed: observed, Result: result}
}

func transportSizeOf(t *testing.T, step Step, data map[string]any) int {
	t.Helper()
	messages, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(messages)
	return len(wire) + transportBytes(data)
}

func toolContent(messages []completion.Message) string {
	for _, message := range messages {
		if message.Role == "tool" {
			return message.Content
		}
	}
	return ""
}

func TestV2Messages_OptionalToolRoundTooLarge_GetsANoticeForThisJudgementOnly(t *testing.T) {
	large := strings.Repeat("L", 20000)
	call := recalledRound(large)
	round := newCapability(call, "round")
	data := map[string]any{"round": round}
	step := Step{Prompt: "p", Context: []ContextItem{{Key: "seen", Value: map[string]any{"source": "transport", "path": "round"}, ToolResult: true}}}
	r := &transportRuntime{data: data, bound: transportBytes(data) + 1000}
	messages, admissions, _, err := v2Messages(step, nil, nil, &Snapshot{}, r)
	if err != nil || !admissions[0].Included {
		t.Fatalf("round not admitted: %v %+v", err, admissions)
	}
	if content := toolContent(messages); !strings.Contains(content, "[not shown: the content of this node, 20000 bytes") {
		t.Fatalf("tool result = %d bytes", len(content))
	}
	if !strings.Contains(string(call.Result), large) || !round.used {
		t.Fatalf("the carried round lost its text or was not consumed")
	}
	if admissions[0].Hash != hashJSON(toolRoundMessages(&selectedCall{Call: call.Call, Result: json.RawMessage(toolContent(messages))})) {
		t.Fatal("the hash does not describe the round that was shown")
	}
	if len(r.withheld) != 1 || !r.withheld[0].ThisStepOnly {
		t.Fatalf("withheld = %+v", r.withheld)
	}
}

func TestV2Messages_OptionalToolRoundThatCannotFit_SendsNoToolMessage(t *testing.T) {
	round := newCapability(recalledRound(strings.Repeat("L", 20000)), "round")
	data := map[string]any{"round": round}
	step := Step{Prompt: "p", Context: []ContextItem{{Key: "seen", Value: map[string]any{"source": "transport", "path": "round"}, ToolResult: true}}}
	without := transportSizeOf(t, Step{Prompt: "p"}, data)
	r := &transportRuntime{data: data, bound: without}
	messages, admissions, _, err := v2Messages(step, nil, nil, &Snapshot{}, r)
	if err != nil || admissions[0].Included || round.used {
		t.Fatalf("round not dropped: %v %+v", err, admissions)
	}
	if len(messages) != 2 || len(r.withheld) != 0 {
		t.Fatalf("messages = %d, withheld = %+v", len(messages), r.withheld)
	}
}

func TestV2Messages_OptionalRowsSharedWithARequiredToolRound_LeaveTheToolResultWhole(t *testing.T) {
	large := strings.Repeat("L", 20000)
	call := recalledRound(large)
	carried := func() map[string]any {
		return map[string]any{"round": newCapability(call, "round"), "seen": call.observed}
	}
	data := carried()
	round := ContextItem{Key: "round", Value: map[string]any{"source": "transport", "path": "round"}, ToolResult: true, Required: true}
	seen := ContextItem{Key: "seen", Value: map[string]any{"source": "transport", "path": "seen"}}
	r := &transportRuntime{data: data, bound: transportSizeOf(t, Step{Prompt: "p", Context: []ContextItem{round}}, carried()) + 1000}
	messages, admissions, _, err := v2Messages(Step{Prompt: "p", Context: []ContextItem{round, seen}}, nil, nil, &Snapshot{}, r)
	if err != nil || !admissions[1].Included {
		t.Fatalf("shared rows not admitted: %v %+v", err, admissions)
	}
	if !strings.Contains(toolContent(messages), large) || !strings.Contains(messages[1].Content, "[not shown: ") {
		t.Fatal("the required tool result lost its text")
	}
}

func TestV2Messages_OptionalToolRoundWithANotice_LeavesTheCarriedRowsWhole(t *testing.T) {
	large := strings.Repeat("L", 20000)
	call := recalledRound(large)
	data := map[string]any{"round": newCapability(call, "round")}
	step := Step{Prompt: "p", Context: []ContextItem{{Key: "seen", Value: map[string]any{"source": "transport", "path": "round"}, ToolResult: true}}}
	r := &transportRuntime{data: data, bound: transportBytes(data) + 1000}
	messages, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, r)
	if err != nil || !strings.Contains(toolContent(messages), "[not shown: ") {
		t.Fatalf("round did not get a notice: %v", err)
	}
	carried, _ := json.Marshal(call.observed)
	if !strings.Contains(string(carried), large) {
		t.Fatal("later steps lost the text")
	}
}

func TestV2Messages_OptionalToolRoundDroppedWhole_DoesNotReturnWithTheNextItem(t *testing.T) {
	large := strings.Repeat("L", 20000)
	data := map[string]any{"round": newCapability(recalledRound(large), "round")}
	round := ContextItem{Key: "seen", Value: map[string]any{"source": "transport", "path": "round"}, ToolResult: true}
	next := ContextItem{Key: "next", Value: "next-sentinel"}
	bound := transportSizeOf(t, Step{Prompt: "p", Context: []ContextItem{next}}, data) + 30000
	messages, admissions, _, err := v2Messages(Step{Prompt: "p", Context: []ContextItem{round, next}}, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: bound})
	if err != nil || !admissions[1].Included {
		t.Fatalf("the next item was not admitted: %v %+v", err, admissions)
	}
	if strings.Contains(toolContent(messages), large) {
		t.Fatalf("the dropped round came back whole: %+v", admissions)
	}
}
