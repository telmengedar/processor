package process

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

func (m *MemoryTarget) UnmarshalJSON(data []byte) error {
	type target MemoryTarget
	var value target
	if err := decode(string(data), &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if strings.TrimSpace(string(fields["access"])) == "null" || value.Access != nil && (*value.Access < 0 || *value.Access > 3) {
		return fmt.Errorf("memory access must be an integer from 0 to 3")
	}
	*m = MemoryTarget(value)
	return nil
}

func exposedNodeIDs(value any) []int64 {
	ids := []int64{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case *receiptHandle:
			ids = append(ids, x.NodeID)
		case map[string]any:
			for key, v := range x {
				if key == "id" || key == "ID" {
					if id, ok := nodeID(v); ok {
						ids = append(ids, id)
					}
				}
				walk(v)
			}
		case []any:
			for _, v := range x {
				walk(v)
			}
		default:
			switch normalized := jsonValue(v).(type) {
			case map[string]any:
				walk(normalized)
			case []any:
				walk(normalized)
			}
		}
	}
	walk(value)
	return ids
}

func (e *Engine) toolV2(ctx context.Context, tool Tool, args map[string]any, r *transportRuntime, exposed []int64, trace *Trace) any {

	if e.scope != nil && e.scope.operator.grounded && tool.Builtin == "select" {
		if value, handled := e.scope.groundingDispatch(ctx, tool, args, r); handled {
			return value
		}
	}
	if tool.Builtin == "graphList" {
		return e.graphList(ctx, tool, args, r)
	}
	if tool.Builtin == "graphApply" {
		return e.applyGraphTool(ctx, tool, args, r)
	}
	if tool.Builtin == "ask" {
		if e.caller == nil || e.scope == nil {
			return map[string]any{"ok": false, "error": failure("caller_unavailable", "caller port unavailable")}
		}
		question, ok := args["question"].(string)
		if !ok || len(args) != 1 {
			return map[string]any{"ok": false, "error": failure("tool_input", "ask requires only question")}
		}
		origin := []callerOrigin{}
		if e.scope.depth == 1 && e.scope.pin.ID != e.scope.operator.Profile.Generator.ID && e.scope.snapshot != nil {
			origin = append(origin, callerOrigin{process: Identity{ID: e.scope.snapshot.ID, Name: e.scope.snapshot.Name, Hash: e.scope.snapshot.Hash}, generated: e.scope.generated})
		}
		answer, err := e.caller.ask(ctx, question, e.scope.budget, origin...)
		if err != nil {
			return map[string]any{"ok": false, "error": asError(err, "caller_cancelled")}
		}
		return map[string]any{"ok": true, "value": map[string]any{"answer": answer}}
	}
	if tool.Builtin == "outbound_record" {
		value := e.outboundRecord(ctx, args)
		if err := e.scope.captureGrounding(tool, args, value, r); err != nil {
			return map[string]any{"ok": false, "error": err}
		}
		return value
	}
	if tool.Builtin == "find_process" || tool.Builtin == "publish_process" || tool.Builtin == "call_process" {
		return e.operatorTool(ctx, tool, args, r.step)
	}
	if e.scope != nil && tool.Builtin != "memorize" {
		copy := *e
		copy.Graph = operatorGraph{operator: e.scope.operator, data: true, outage: &e.scope.readOutage}
		value := copy.tool(ctx, tool, args, trace)
		if err := e.scope.captureGrounding(tool, args, value, r); err != nil {
			return map[string]any{"ok": false, "error": err}
		}
		return value
	}
	if tool.Builtin != "memorize" {
		return e.tool(ctx, tool, args, trace)
	}
	text, ok := args["text"].(string)
	if !ok || !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return map[string]any{"ok": false, "error": failure("tool_input", "memorize requires nonblank Unicode text")}
	}
	about := int64(0)
	if value, exists := args["about"]; exists {
		var valid bool
		about, valid = nodeID(value)
		if !valid || !slices.Contains(exposed, about) {
			return map[string]any{"ok": false, "error": failure("tool_input", "about must be an exposed node reference")}
		}
	}
	writer, ok := e.Graph.(MemoryWriter)
	if !ok {
		return map[string]any{"ok": false, "error": failure("tool_unavailable", "memory writer unavailable")}
	}
	observed, err := writer.Memorize(ctx, MemoryRequest{Target: *tool.Memory, Text: text, About: about})
	if err != nil || !observed.Confirmed || observed.State != "stored" || observed.NodeID <= 0 || observed.ContentHash != Hash(text) {
		observed.Confirmed = false
		return map[string]any{"ok": false, "error": failure("memory_write_incomplete", "memory write or required readback was not confirmed"), "repair": observed}
	}
	receipt := &receiptHandle{MemoryReceipt: MemoryReceipt{Operation: "memorize", NodeID: observed.NodeID, ContentHash: observed.ContentHash, StepID: r.step, Visit: r.visit}}
	r.receipts = append(r.receipts, receipt)
	r.fresh = append(r.fresh, receipt)
	return map[string]any{"ok": true, "value": receipt}
}
