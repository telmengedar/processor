package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/process"
)

func selectSchema() process.Schema {
	return process.Schema{Type: "object", Properties: map[string]process.Schema{"factsBrief": {Type: "string"}, "nextMoveText": {Type: "string"}}, Required: []string{"factsBrief", "nextMoveText"}}
}

func carrierBlueprint(steps []samplingStep) process.Blueprint {
	b := samplingBlueprint(steps)
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == "end" {
			raw, _ := json.Marshal(b.Nodes[i].Body)
			var body map[string]any
			json.Unmarshal(raw, &body)
			b.Nodes[i].Body = body
		}
	}
	return b
}

func selectBlueprint() process.Blueprint {
	b := carrierBlueprint([]samplingStep{{}})
	body := draftBody(&b, "s0")
	body["decisionMode"] = "select-schema"
	body["exports"] = map[string]any{"decision": binding("result", "")}
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "select", Type: "process-tool", Name: "assess", Body: process.Tool{Version: 2, Name: "assess", Description: "Select data", Builtin: "select", Schema: selectSchema()}})
	b.Edges = append(b.Edges, process.DraftEdge{From: "select", To: "s0", Role: "tool"})
	for i := range b.Edges {
		if b.Edges[i].From == "s0" {
			b.Edges[i].Default = false
			b.Edges[i].When = &process.Predicate{Path: "kind", Equals: "tool"}
		}
	}
	draftBody(&b, "end")["output"] = map[string]any{"reply": binding("transport", "decision.args.nextMoveText")}
	return b
}

func runSelect(t *testing.T, b process.Blueprint, m completion.Model) process.Response {
	t.Helper()
	g, p := authored(t, b)
	return (&process.Engine{Graph: g, Model: m}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
}

func TestExplicitSelectCarrierBinding(t *testing.T) {
	b := selectBlueprint()
	g, p := authored(t, b)
	s, err := process.Load(context.Background(), g, process.Request{ProcessID: p.ProcessID})
	if err != nil {
		t.Fatal(err)
	}
	if s.Steps[p.Members["s0"]].DecisionMode != "select-schema" {
		t.Fatal("mode lost")
	}
	exported, _, err := process.Export(s)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(exported)
	var printed process.Blueprint
	if json.Unmarshal(raw, &printed) != nil {
		t.Fatal("export JSON invalid")
	}
	roundGraph, roundPublication := authored(t, printed)
	roundSnapshot, roundErr := process.Load(context.Background(), roundGraph, process.Request{ProcessID: roundPublication.ProcessID})
	if roundErr != nil || roundSnapshot.Steps[roundPublication.Members["s0"]].DecisionMode != "select-schema" {
		t.Fatalf("literal export/reimport lost mode: %v", roundErr)
	}

	if !strings.Contains(string(raw), `"decisionMode":"select-schema"`) {
		t.Fatal("export lost mode")
	}
	for _, name := range []string{"unknown", "no-tool", "multi", "nonselect", "python", "memory", "v1", "return", "null", "wrong-type", "schema", "code", "action"} {
		t.Run(name, func(t *testing.T) {
			b := selectBlueprint()
			body := draftBody(&b, "s0")
			switch name {
			case "unknown":
				body["decisionMode"] = "required"
			case "null":
				body["decisionMode"] = nil
			case "wrong-type":
				body["decisionMode"] = true
			case "no-tool":
				b.Edges = b.Edges[:len(b.Edges)-1]
			case "multi":
				b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "other", Type: "process-tool", Name: "other", Body: process.Tool{Version: 2, Name: "other", Description: "Other", Builtin: "select", Schema: selectSchema()}})
				b.Edges = append(b.Edges, process.DraftEdge{From: "other", To: "s0", Role: "tool"})
			case "v1":
				b = process.GangolfChat("knowledge")
				draftBody(&b, "assess_situation")["decisionMode"] = "select-schema"
			case "code":
				b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "code", Type: "process-step-code", Name: "code", Body: "def execute(c): return {}"})
				b.Edges = append(b.Edges, process.DraftEdge{From: "code", To: "s0", Role: "code"})
			case "action":
				body["kind"] = "action"
			case "return":
				delete(body, "decisionMode")
				draftBody(&b, "end")["decisionMode"] = "select-schema"
			default:
				for i := range b.Nodes {
					if b.Nodes[i].Symbol == "select" {
						tool := b.Nodes[i].Body.(process.Tool)
						switch name {
						case "nonselect":
							tool.Builtin = "read_node"
						case "python":
							tool.Python = "return 1"
						case "memory":
							tool.Memory = &process.MemoryTarget{}
						case "schema":
							tool.Schema.Type = "string"
						}
						b.Nodes[i].Body = tool
					}
				}
			}
			g := newGraph()
			_, err := process.Import(context.Background(), g, b)
			if err == nil || len(g.publications) != 0 {
				t.Fatalf("invalid binding published: %v", err)
			}
		})
	}
}

func TestExplicitSelectCarrierStrictDecode(t *testing.T) {
	valid := `{"factsBrief":"grounded","nextMoveText":""}`
	cases := []struct{ name, raw, code string }{
		{"emptyMove", valid, ""}, {"move", `{"factsBrief":"grounded","nextMoveText":"reply"}`, ""},
		{"missing", `{"factsBrief":"private-value"}`, "tool_input"}, {"wrong", `{"factsBrief":1,"nextMoveText":""}`, "tool_input"}, {"extra", `{"factsBrief":"x","nextMoveText":"","secret":"private-value"}`, "tool_input"},
		{"duplicate", `{"factsBrief":"x","factsBrief":"y","nextMoveText":""}`, "invalid_decision"}, {"nestedDuplicate", `{"factsBrief":{"x":1,"x":2},"nextMoveText":""}`, "invalid_decision"},
		{"trailing", valid + ` {}`, "invalid_decision"}, {"prose", "private-value", "invalid_decision"}, {"fence", "```json\n" + valid + "\n```", "invalid_decision"},
		{"blank", "  ", "invalid_decision"}, {"null", "null", "invalid_decision"}, {"array", "[]", "invalid_decision"}, {"scalar", `"text"`, "invalid_decision"}, {"partial", `{"factsBrief":"private-value`, "invalid_decision"}, {"utf8", string([]byte{'{', '"', 255, '"', ':', '1', '}'}), "invalid_decision"}, {"depth", strings.Repeat("[", 66) + "0" + strings.Repeat("]", 66), "invalid_decision"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := selectBlueprint()
			draftBody(&b, "s0")["noAnswerRetry"] = map[string]any{"attempts": 2, "temperature": .3}
			calls := 0
			r := runSelect(t, b, modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
				calls++
				if in.ResponseSchema == nil || len(in.Tools) != 1 {
					t.Fatal("declared mode not requested")
				}
				return completion.Result{Structured: json.RawMessage(tc.raw)}, nil
			}))
			if calls != 1 {
				t.Fatalf("hidden retries: %d", calls)
			}
			if tc.code == "" {
				if r.Error != nil || r.Status != "completed" {
					t.Fatalf("valid selection failed: %+v", r)
				}
				return
			}
			if r.Error == nil || r.Error.Code != tc.code || strings.Contains(r.Error.Message, "private-value") {
				t.Fatalf("rejection/privacy: %+v", r)
			}
		})
	}
	for _, name := range []string{"missing", "text", "calls", "length", "ordinary-structured"} {
		t.Run(name, func(t *testing.T) {
			b := selectBlueprint()
			result := completion.Result{Structured: json.RawMessage(valid)}
			switch name {
			case "missing":
				result.Structured = nil
				result.Text = valid
			case "text":
				result.Text = "private-value"
			case "calls":
				result.Calls = []completion.Call{{ID: "id", Name: "assess", Arguments: json.RawMessage(valid)}}
			case "length":
				result.FinishReason = "length"
			case "ordinary-structured":
				delete(draftBody(&b, "s0"), "decisionMode")
			}
			r := runSelect(t, b, modelFunc(func(context.Context, completion.Request) (completion.Result, error) { return result, nil }))
			if r.Error == nil || r.Error.Code != "invalid_decision" {
				t.Fatalf("mixed carrier accepted: %+v", r)
			}
		})
	}
}

func TestExplicitSelectCarrierDefaultUnchanged(t *testing.T) {
	for _, text := range []string{"ordinary prose", `{"factsBrief":"x","nextMoveText":"reply"}`} {
		t.Run(text, func(t *testing.T) {
			b := selectBlueprint()
			delete(draftBody(&b, "s0"), "decisionMode")
			b.Edges[1].Default = true
			b.Edges[1].When = nil
			draftBody(&b, "end")["output"] = map[string]any{"reply": binding("transport", "decision.reply")}
			calls := 0
			r := runSelect(t, b, modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
				calls++
				if in.ResponseSchema != nil || len(in.Tools) != 1 {
					t.Fatal("default offering changed")
				}
				return completion.Result{Text: text}, nil
			}))
			if r.Error != nil || r.Output["reply"] != text || calls != 1 {
				t.Fatalf("default changed: %+v", r)
			}
		})
	}
}

func TestExplicitSelectCarrierBudgetAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		err        error
		cancel     bool
	}{
		{"provider", "model_unavailable", errors.New("private-value"), false}, {"unsupported", "invalid_model", completion.ErrUnsupportedResponseSchema, false}, {"envelope", "invalid_decision", completion.ErrInvalidStructuredResponse, false}, {"cancel", "process_cancelled", context.Canceled, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := selectBlueprint()
			b.MaxJudgements = 1
			draftBody(&b, "s0")["noAnswerRetry"] = map[string]any{"attempts": 2, "temperature": .2}
			g, p := authored(t, b)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			r := (&process.Engine{Graph: g, Model: modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
				calls++
				if in.ResponseSchema == nil {
					t.Fatal("missing schema")
				}
				if tc.cancel {
					cancel()
				}
				return completion.Result{}, tc.err
			})}).Run(ctx, process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
			if calls != 1 || r.Error == nil || r.Error.Code != tc.code || strings.Contains(r.Error.Message, "private-value") {
				t.Fatalf("calls=%d result=%+v", calls, r)
			}
		})
	}
	t.Run("unsupportedHTTP", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
		defer srv.Close()
		r := runSelect(t, selectBlueprint(), openaicompat.NewClient(srv.URL, "q3", "", loop.Sampling{}, srv.Client()))
		if r.Error == nil || r.Error.Code != "invalid_model" || calls != 0 {
			t.Fatalf("downgraded unsupported carrier: %+v calls%d", r, calls)
		}
	})
}

func TestExplicitSelectCarrierSelectedModelIsolation(t *testing.T) {
	for _, selection := range []string{"step", "run", "configured"} {
		t.Run(selection, func(t *testing.T) {
			b := selectBlueprint()
			if selection == "step" {
				draftBody(&b, "s0")["model"] = "q4"
			}
			g, p := authored(t, b)
			schemas := 0
			ordinary := 0
			var models []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&in) != nil {
					t.Error("invalid request")
				}
				if r.URL.Path == "/api/show" {
					io.WriteString(w, `{}`)
					return
				}
				var model string
				json.Unmarshal(in["model"], &model)
				models = append(models, model)
				if in["format"] != nil {
					schemas++
					if in["tools"] != nil || in["tool_choice"] != nil || string(in["stream"]) != "false" || string(in["think"]) != "false" {
						t.Error("constraint wire wrong")
					}
					var schema process.Schema
					json.Unmarshal(in["format"], &schema)
					if !reflect.DeepEqual(schema, selectSchema()) {
						t.Error("schema changed")
					}
					io.WriteString(w, `{"done":true,"message":{"role":"assistant","content":"{\"factsBrief\":\"x\",\"nextMoveText\":\"reply\"}"},"done_reason":"stop"}`)
				} else {
					ordinary++
					if in["tools"] == nil {
						t.Error("ordinary tools lost")
					}
					io.WriteString(w, `{"message":{"content":"{\"text\":true}"},"done_reason":"stop"}`)
				}
			}))
			defer srv.Close()
			client := ollama.NewClient(srv.URL, "q3", "", loop.Sampling{}, srv.Client())
			e := &process.Engine{Graph: g, Model: client}
			req := process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}}
			if selection == "run" {
				m := "q4"
				req.Model = &m
			}
			r := e.Run(context.Background(), req)
			if r.Error != nil || r.Output["reply"] != "reply" || schemas != 1 {
				t.Fatalf("selected run: %+v", r)
			}
			expected := "q3"
			if selection != "configured" {
				expected = "q4"
			}
			if models[0] != expected {
				t.Fatalf("selected %v", models)
			}
			result, err := client.Complete(context.Background(), completion.Request{Tools: []completion.Tool{{Name: "ordinary", Parameters: json.RawMessage(`{"type":"object"}`)}}})
			if err != nil || result.Structured != nil || result.Text != `{"text":true}` || ordinary != 1 || models[1] != "q3" {
				t.Fatalf("client mutation: %+v %v %v", result, err, models)
			}
		})
	}
}

func TestAssessmentCarrierSemanticTransport(t *testing.T) {
	for _, budget := range []int{3, 4, 6} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) {
			b := carrierBlueprint([]samplingStep{{}, {}, {}, {}})
			b.MaxJudgements = budget
			b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "persona", Type: "knowledge", Name: "persona", Body: "persona-sentinel"})
			b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "pick", Type: "process-tool", Name: "assess", Body: process.Tool{Version: 2, Name: "assess", Description: "Select data", Builtin: "select", Schema: selectSchema()}})
			b.Edges = append(b.Edges, process.DraftEdge{From: "pick", To: "s1", Role: "tool"})
			assessment := draftBody(&b, "s1")
			assessment["decisionMode"] = "select-schema"
			assessment["model"] = "q4"
			assessment["context"] = []any{map[string]any{"key": "policy", "value": "policy-sentinel", "required": true}, map[string]any{"key": "persona", "node": symbolic("persona"), "required": true}, map[string]any{"key": "history", "value": []any{"history-sentinel"}, "required": true}, map[string]any{"key": "recalled", "value": []any{"recalled-sentinel"}, "required": true}}
			assessment["exports"] = map[string]any{"decision": binding("result", ""), "recalled": []any{"recalled-sentinel"}}
			compose := draftBody(&b, "s2")
			compose["input"] = binding("transport", "decision.args")
			compose["context"] = []any{map[string]any{"key": "recalled", "value": binding("transport", "recalled"), "required": true}}
			compose["exports"] = map[string]any{"reply": binding("result", "reply")}
			checker := draftBody(&b, "s3")
			checker["exports"] = map[string]any{"reply": binding("transport", "reply")}
			if budget == 6 {
				checker["noAnswerRetry"] = map[string]any{"attempts": 2, "temperature": .2}
			}
			draftBody(&b, "end")["output"] = map[string]any{"reply": binding("transport", "reply")}
			g, p := authored(t, b)
			calls := 0
			var seenAssessment bool
			var composeSeen bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/show" {
					io.WriteString(w, `{}`)
					return
				}
				calls++
				var in struct {
					Model    string
					Messages []completion.Message
					Format   json.RawMessage
					Tools    json.RawMessage
				}
				json.NewDecoder(r.Body).Decode(&in)
				if len(in.Messages) != 2 || in.Messages[0].Role != "system" || in.Messages[1].Role != "user" {
					t.Error("roles changed")
				}
				content := "okay"
				if in.Messages[0].Content == "task-s1" {
					seenAssessment = true
					if in.Model != "q4" || in.Format == nil || in.Tools != nil {
						t.Error("selected constraint missing")
					}
					for _, value := range []string{"policy-sentinel", "persona-sentinel", "history-sentinel", "recalled-sentinel"} {
						if !strings.Contains(in.Messages[1].Content, value) {
							t.Error("admission missing", value)
						}
					}
					content = `{"factsBrief":"grounded","nextMoveText":""}`
				} else if in.Messages[0].Content == "task-s2" {
					composeSeen = true
					if in.Format != nil || in.Model != "q3" || !strings.Contains(in.Messages[1].Content, `"nextMoveText":""`) || !strings.Contains(in.Messages[1].Content, "recalled-sentinel") {
						t.Error("deferred projection/context changed")
					}
					content = "final-reply"
				} else if in.Messages[0].Content == "task-s3" && budget == 6 && calls < 6 {
					content = " "
				}
				json.NewEncoder(w).Encode(map[string]any{"done": true, "done_reason": "stop", "message": map[string]any{"role": "assistant", "content": content}})
			}))
			defer srv.Close()
			result := (&process.Engine{Graph: g, Model: ollama.NewClient(srv.URL, "q3", "", loop.Sampling{}, srv.Client())}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})
			if !seenAssessment || !composeSeen || calls != budget {
				t.Fatalf("scenario calls=%d result=%+v", calls, result)
			}
			if budget == 3 {
				if result.Error == nil || result.Error.Code != "judgement_limit" {
					t.Fatalf("cap not enforced %+v", result)
				}
			} else if result.Error != nil || result.Output["reply"] != "final-reply" {
				t.Fatalf("composition failed: %+v", result)
			}
		})
	}
}

func TestExplicitSelectCarrierSentinelMapping(t *testing.T) {
	for _, declared := range []bool{false, true} {
		for _, wrapped := range []bool{false, true} {
			for _, sentinel := range []error{completion.ErrInvalidStructuredResponse, completion.ErrUnsupportedResponseSchema} {
				t.Run(fmt.Sprintf("%v/%v/%v", declared, wrapped, sentinel), func(t *testing.T) {
					b := selectBlueprint()
					if !declared {
						delete(draftBody(&b, "s0"), "decisionMode")
					}
					calls := 0
					err := sentinel
					if wrapped {
						err = fmt.Errorf("private-value: %w", err)
					}
					r := runSelect(t, b, modelFunc(func(_ context.Context, in completion.Request) (completion.Result, error) {
						calls++
						if (in.ResponseSchema != nil) != declared {
							t.Fatal("wrong mode scenario")
						}
						return completion.Result{}, err
					}))
					want := "model_unavailable"
					if declared {
						want = "invalid_model"
						if errors.Is(err, completion.ErrInvalidStructuredResponse) {
							want = "invalid_decision"
						}
					}
					if calls != 1 || r.Error == nil || r.Error.Code != want || strings.Contains(r.Error.Message, "private-value") {
						t.Fatalf("wrong error: %+v calls%d", r, calls)
					}
				})
			}
		}
	}
}

func TestExplicitSelectCarrierAmbiguousEnvelopeNative(t *testing.T) {
	content := `{\"factsBrief\":\"grounded\",\"nextMoveText\":\"reply\"}`
	for _, tc := range []struct{ name, raw string }{
		{"done", `{"done":false,"Done":true,"message":{"role":"assistant","content":"` + content + `"}}`},
		{"role", `{"done":true,"message":{"role":"user","Role":"assistant","content":"` + content + `"}}`},
		{"content", `{"done":true,"message":{"role":"assistant","content":"private-sentinel","Content":"` + content + `"}}`},
		{"doneReversed", `{"Done":false,"done":true,"message":{"role":"assistant","content":"` + content + `"}}`},
		{"roleReversed", `{"done":true,"message":{"Role":"user","role":"assistant","content":"` + content + `"}}`},
		{"contentReversed", `{"done":true,"message":{"Content":"private-sentinel","content":"` + content + `","role":"assistant"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var in map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&in) != nil || in["format"] == nil || in["tools"] != nil {
					t.Error("declared mode scenario missing")
				}
				io.WriteString(w, tc.raw)
			}))
			defer srv.Close()
			b := selectBlueprint()
			draftBody(&b, "s0")["noAnswerRetry"] = map[string]any{"attempts": 2, "temperature": .3}
			result := runSelect(t, b, ollama.NewClient(srv.URL, "q4", "", loop.Sampling{}, srv.Client()))
			if calls != 1 || result.Error == nil || result.Error.Code != "invalid_decision" || result.Status == "completed" {
				t.Fatalf("ambiguous envelope reached native selection: calls=%d status=%s error=%v", calls, result.Status, result.Error)
			}
			if strings.Contains(result.Error.Message, "private-sentinel") {
				t.Fatal("private value leaked")
			}
		})
	}
}
