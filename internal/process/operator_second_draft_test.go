package process

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func drafting(t *testing.T, received *[]map[string]any, proposals ...Proposal) func(completion.Request) (completion.Result, bool) {
	return func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 || r.Tools[0].Name != "workflow_submission" {
			return completion.Result{}, false
		}
		var request struct {
			Input struct {
				Failure map[string]any `json:"failure"`
			} `json:"input"`
		}
		if err := json.Unmarshal([]byte(r.Messages[1].Content), &request); err != nil {
			t.Error(err)
		}
		proposal := proposals[min(len(*received), len(proposals)-1)]
		*received = append(*received, request.Input.Failure)
		return taskSubmission("workflow_submission", proposal), true
	}
}

func proposing(b Blueprint) Proposal {
	b = clarified(b)
	return Proposal{Outcome: "propose", TaskClass: "Draft supplied notes", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &b}
}

func summarizing(change func(map[string]any)) Blueprint {
	b := generatedFixtureBlueprint()
	change(b.Nodes[0].Body.(map[string]any))
	return b
}

func enteringAtReturn() Blueprint {
	b := generatedFixtureBlueprint()
	finish := b.Nodes[2].Body.(Step)
	finish.Key = "done"
	b.Nodes[2].Body, b.Entry = finish, "finish"
	return b
}

func answering(literal string) Blueprint {
	b := generatedFixtureBlueprint()
	finish := b.Nodes[2].Body.(Step)
	finish.Output = map[string]any{"answer": literal}
	b.Nodes[2].Body = finish
	return b
}

func binding(field string) Blueprint {
	return summarizing(func(step map[string]any) {
		unchecked := map[string]any{"source": "argument", "path": "task..secret key"}
		if field == "context" {
			step["context"] = []any{map[string]any{"key": "extra", "value": unchecked}}
			return
		}
		step[field] = map[string]any{"extra": unchecked}
	})
}

func sharingASymbol() Blueprint {
	b := generatedFixtureBlueprint()
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "summarize", Type: "process-step", Name: "second", Body: map[string]any{"version": 2, "key": "second", "kind": "judgement", "model": "other"}})
	return b
}

func contractChangedWithUnnamedStep() Blueprint {
	b := generatedFixtureBlueprint()
	b.Nodes[0].Symbol = ""
	b.Outputs = map[string]Declaration{"reply": {Type: "string"}}
	return b
}

func edged(change func(*Blueprint)) Blueprint {
	b := generatedFixtureBlueprint()
	change(&b)
	return b
}

func descriptorStatuses(store *operatorFixtureStore) map[string]int {
	statuses := map[string]int{}
	for _, node := range store.owners {
		if node.Type == "process-capability" {
			statuses[node.Status]++
		}
	}
	return statuses
}

func rejections(store *operatorFixtureStore) int {
	count := 0
	for _, node := range store.nodes {
		if node.Type == "process-feedback" && node.Name == rejectionName {
			count++
		}
	}
	return count
}

func TestSecondDraftReceivesFailureReason(t *testing.T) {
	t.Parallel()
	invalidParameter := proposing(generatedFixtureBlueprint())
	invalidParameter.Parameters = map[string]string{"parameters.secret key": "Value"}
	for _, test := range []struct {
		name    string
		first   Proposal
		stage   string
		code    string
		message string
		step    string
		kept    string
	}{
		{"draft with an unreachable step", proposing(enteringAtReturn()), "publication", "invalid_definition", "unreachable member step: the entry step does not lead to it: done", "summarize", ""},
		{"draft refused at a step by admission", proposing(summarizing(func(step map[string]any) { step["model"] = "other" })), "publication", "invalid_proposal", "generated model override forbidden", "summarize", ""},
		{"draft with a thinking override", proposing(summarizing(func(step map[string]any) { step["thinking"] = "high" })), "publication", "invalid_proposal", "generated thinking override forbidden", "summarize", ""},
		{"draft with an unknown step field", proposing(summarizing(func(step map[string]any) { step["unknown"] = 1 })), "publication", "invalid_proposal", "invalid generated step", "summarize", ""},
		{"draft with an invalid input binding", proposing(binding("input")), "publication", "invalid_proposal", "", "summarize", ""},
		{"draft with an invalid output binding", proposing(binding("output")), "publication", "invalid_proposal", "", "summarize", ""},
		{"draft with an invalid export binding", proposing(binding("exports")), "publication", "invalid_proposal", "", "summarize", ""},
		{"draft with an invalid context binding", proposing(binding("context")), "publication", "invalid_proposal", "", "summarize", ""},
		{"draft with an unresolved reference in a step", proposing(summarizing(func(step map[string]any) { step["input"] = map[string]any{"nodeRef": "nowhere"} })), "publication", "invalid_proposal", "process operation failed", "summarize", "operator_failed"},
		{"draft with an edge without condition or default", proposing(edged(func(b *Blueprint) { b.Edges[1].Default = false })), "publication", "invalid_proposal", "process operation failed", "", "operator_failed"},
		{"draft with an unknown reference role", proposing(edged(func(b *Blueprint) { b.Edges[0].Role = "unknown" })), "publication", "invalid_proposal", "process operation failed", "", "operator_failed"},
		{"draft refused as a whole beside an unnamed step", proposing(contractChangedWithUnnamedStep()), "publication", "invalid_proposal", "generated process contract differs from task contract", "", ""},
		{"draft whose refused symbol names two steps", proposing(sharingASymbol()), "publication", "invalid_proposal", "generated model override forbidden", "", ""},
		{"draft with an invalid step key", proposing(summarizing(func(step map[string]any) { step["key"] = "secret key" })), "publication", "invalid_definition", "invalid step", "", ""},
		{"draft with an invalid parameter key", invalidParameter, "publication", "invalid_proposal", "a key in the proposal's `parameters` list is not a valid path", "", ""},
		{"failed first run", proposing(exporting("nothing")), "execution", "invalid_binding", "binding path missing from result: nothing", "summarize", ""},
		{"blank answer", proposing(answering("  ")), "execution", "invalid_output", "workflow answer is blank", "finish", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			received := []map[string]any{}
			o, store, _ := groundingFixture(t, drafting(t, &received, test.first, proposing(generatedFixtureBlueprint())))
			event := groundedTask(t, o)
			receipt, body := storedReceiptOf(t, store, event.RunID)
			if event.Outcome != "answered" || len(received) != 2 || len(received[0]) != 0 || len(receipt.Failures) != 1 {
				t.Fatalf("no second draft after a failure: %+v received=%v failures=%+v", event, received, receipt.Failures)
			}
			kept := receipt.Failures[0]
			if test.message == "" {
				test.message = kept.Message
			}
			want := map[string]any{"stage": test.stage, "code": test.code, "message": test.message}
			if test.step != "" {
				want["step"] = test.step
			}
			if !reflect.DeepEqual(received[1], want) {
				t.Fatalf("generator received %v, want %v", received[1], want)
			}
			if kept.Stage != test.stage || kept.Code != cmp.Or(test.kept, test.code) || kept.Message != test.message || kept.Step != test.step {
				t.Fatalf("receipt kept %+v", kept)
			}
			if strings.Contains(body, "secret key") {
				t.Fatalf("unchecked key reached the receipt: %s", body)
			}
		})
	}
	t.Run("failed first run in ungrounded mode", func(t *testing.T) {
		t.Parallel()
		received := []map[string]any{}
		first, second := proposing(exporting("nothing")), proposing(generatedFixtureBlueprint())
		delete(first.Blueprint.Inputs, "clarifications")
		delete(second.Blueprint.Inputs, "clarifications")
		o, store, _ := operatorFixture(t, drafting(t, &received, first, second))
		result, _, _ := runReceipt(t, o, store)
		want := map[string]any{"stage": "execution", "code": "invalid_binding", "message": "binding path missing from result: nothing", "step": "summarize"}
		if result.Outcome != "answered" || len(received) != 2 || !reflect.DeepEqual(received[1], want) {
			t.Fatalf("result=%+v received=%v", result, received)
		}
	})
	t.Run("overlong step key is left out", func(t *testing.T) {
		t.Parallel()
		key := strings.Repeat("k", 600)
		received := []map[string]any{}
		refused := summarizing(func(step map[string]any) { step["key"], step["model"] = key, "other" })
		o, store, _ := groundingFixture(t, drafting(t, &received, proposing(refused), proposing(generatedFixtureBlueprint())))
		event := groundedTask(t, o)
		receipt, _ := storedReceiptOf(t, store, event.RunID)
		want := map[string]any{"stage": "publication", "code": "invalid_proposal", "message": "generated model override forbidden"}
		if len(receipt.Failures) != 1 || receipt.Failures[0].Step != key || len(received) != 2 || !reflect.DeepEqual(received[1], want) {
			t.Fatalf("event=%+v received=%v failures=%+v", event, received, receipt.Failures)
		}
	})
	t.Run("assessor rejection keeps its reason", func(t *testing.T) {
		t.Parallel()
		received := []map[string]any{}
		second := proposing(generatedFixtureBlueprint())
		second.Blueprint.Name = "Repaired summary"
		draft := drafting(t, &received, proposing(generatedFixtureBlueprint()), second)
		assessments := 0
		o, _, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
			if len(r.Tools) > 0 && r.Tools[0].Name == "assessment_submission" {
				assessments++
				return taskSubmission("assessment_submission", map[string]any{"accepted": assessments > 1, "grounded": assessments > 1, "explanation": "Unsupported capacity claim."}), true
			}
			return draft(r)
		})
		event := groundedTask(t, o)
		if event.Outcome != "answered" || len(received) != 2 || received[1]["code"] != "grounding_rejected" || received[1]["reason"] != "Unsupported capacity claim." {
			t.Fatalf("event=%+v received=%v", event, received)
		}
	})
}

func TestUnreachableStepRefusalNamesEntry(t *testing.T) {
	t.Parallel()
	err := Validate(context.Background(), enteringAtReturn())
	where, located := LocationOf(err)
	refused := asError(err, "")
	if refused.Code != "invalid_definition" || refused.Message != "unreachable member step: the entry step does not lead to it: done" {
		t.Fatalf("refusal=%+v", refused)
	}
	if !located || where.Symbol != "summarize" {
		t.Fatalf("location=%+v", where)
	}
}

func TestFailedFirstRunWithdrawsNewProcess(t *testing.T) {
	t.Parallel()
	const looping = "def execute(c):\n return {'mode':'result','value':{}}\ndef traversal(c):\n return 'next'\n"
	for _, test := range []struct {
		name     string
		first    Blueprint
		approved []string
		silent   bool
		code     string
	}{
		{"missing binding", exporting("nothing"), nil, false, "invalid_binding"},
		{"model without an answer", generatedFixtureBlueprint(), nil, true, "no_answer"},
		{"own visit bound", codingBlueprint(looping), []string{looping}, false, "visit_limit"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			received := []map[string]any{}
			second := proposing(generatedFixtureBlueprint())
			second.Blueprint.Name = "Replacement summary"
			draft := drafting(t, &received, proposing(test.first), second)
			silent := test.silent
			o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
				if silent && len(r.Tools) == 0 {
					silent = false
					return completion.Result{}, true
				}
				return draft(r)
			})
			approve(t, o, store, test.approved...)
			event := groundedTask(t, o)
			receipt, _ := storedReceiptOf(t, store, event.RunID)
			if event.Outcome != "answered" || len(receipt.Failures) != 1 || receipt.Failures[0].Code != test.code {
				t.Fatalf("event=%+v failures=%+v", event, receipt.Failures)
			}
			if got := descriptorStatuses(store); !reflect.DeepEqual(got, map[string]int{"failed": 1, "active": 1}) || rejections(store) != 1 {
				t.Fatalf("statuses=%v rejections=%d", got, rejections(store))
			}
			for id, node := range store.owners {
				if node.Type != "process-capability" || node.Status != "failed" {
					continue
				}
				fresh, _, _ := store.OperatorNode(context.Background(), id)
				withdrawn, err := o.capability(fresh)
				if err != nil {
					t.Fatal(err)
				}
				if rejected, err := o.rejection(context.Background(), withdrawn); err != nil || !rejected || withdrawn.Process != *receipt.Failures[0].Process {
					t.Fatalf("rejected=%v err=%v withdrawn=%+v", rejected, err, withdrawn.Process)
				}
			}
		})
	}
}

func TestFailedReuseKeepsProcessActive(t *testing.T) {
	t.Parallel()
	silent := false
	o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
		return completion.Result{}, silent && len(r.Tools) == 0
	})
	first := groundedTask(t, o)
	if first.Outcome != "answered" {
		t.Fatalf("the reused process never worked: %+v", first)
	}
	silent = true
	second := groundedTask(t, o)
	receipt, _ := storedReceiptOf(t, store, second.RunID)
	if second.Outcome != "failed" || second.Usage.Generations != 0 || second.Usage.Executions != 1 || len(receipt.Failures) != 1 || receipt.Failures[0].Code != "no_answer" {
		t.Fatalf("no failed reuse: %+v failures=%+v", second, receipt.Failures)
	}
	if got := descriptorStatuses(store); !reflect.DeepEqual(got, map[string]int{"active": 1}) || rejections(store) != 0 {
		t.Fatalf("statuses=%v rejections=%d", got, rejections(store))
	}
}

func unsandboxed(t *testing.T, o *Operator) {
	t.Helper()
	python := o.Engine.Python
	shim := filepath.Join(t.TempDir(), "python-without-sandbox")
	program := "#!" + python.scriptExecutable + `
import sys,io
raw=sys.stdin.buffer.read()
if b'"source":"# sandboxless' in raw:
    sys.exit(1)
sys.stdin=io.TextIOWrapper(io.BytesIO(raw))
exec(sys.argv[3])
`
	if err := os.WriteFile(shim, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	o.Engine.Python.scriptExecutable = shim
}

func failingLeaf(o *Operator, cause error) {
	inner := o.Engine.Model
	o.Engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
		if len(r.Tools) == 0 {
			return completion.Result{}, cause
		}
		return inner.Complete(ctx, r)
	})
}

func keptActive(t *testing.T, store *operatorFixtureStore, run int64, code string) {
	t.Helper()
	receipt, _ := storedReceiptOf(t, store, run)
	if len(receipt.Failures) == 0 || receipt.Failures[0].Stage != "execution" || receipt.Failures[0].Code != code {
		t.Fatalf("the first run did not fail with %s: %+v", code, receipt.Failures)
	}
	if got := descriptorStatuses(store); !reflect.DeepEqual(got, map[string]int{"active": 1}) || rejections(store) != 0 {
		t.Fatalf("statuses=%v rejections=%d", got, rejections(store))
	}
}

func TestOutageKeepsNewProcessActive(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		cause error
		code  string
	}{
		{"model unavailable", errors.New("fixture model outage"), "model_unavailable"},
		{"model rate limited", completion.ErrModelRateLimited, "model_rate_limited"},
		{"model budget refused", completion.ErrModelBudgetRefused, "model_budget_refused"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			o, store, _ := groundingFixture(t, nil)
			failingLeaf(o, test.cause)
			event := groundedTask(t, o)
			keptActive(t, store, event.RunID, test.code)
		})
	}
	t.Run("sandbox unavailable for a code step", func(t *testing.T) {
		t.Parallel()
		const source = "# sandboxless\ndef execute(c):\n return {'mode':'result','value':{}}\ndef traversal(c):\n return 'next'\n"
		received := []map[string]any{}
		o, store, _ := groundingFixture(t, drafting(t, &received, proposing(codingBlueprint(source))))
		approve(t, o, store, source)
		unsandboxed(t, o)
		event := groundedTask(t, o)
		keptActive(t, store, event.RunID, "script_sandbox_unavailable")
	})
	t.Run("sandbox unavailable for a code tool", func(t *testing.T) {
		t.Parallel()
		const source = "# sandboxless\ndef run(args):\n return ''"
		received := []map[string]any{}
		o, store, _ := groundingFixture(t, drafting(t, &received, proposing(registeredToolBlueprint("sorter", registeredSortTool()))))
		plantRegistration(t, store, o, registeredSortTool(), source, "active")
		unsandboxed(t, o)
		event := groundedTask(t, o)
		keptActive(t, store, event.RunID, "invalid_binding")
		receipt, _ := storedReceiptOf(t, store, event.RunID)
		if len(receipt.CodeTools) != 1 || receipt.CodeTools[0].Outcome != "script_sandbox_unavailable" {
			t.Fatalf("tools=%+v", receipt.CodeTools)
		}
	})
	t.Run("task budget", func(t *testing.T) {
		t.Parallel()
		temperature := 0.5
		b := summarizing(func(step map[string]any) {
			step["noAnswerRetry"] = RetryPolicy{Attempts: 40, Temperature: &temperature}
		})
		b.MaxJudgements = 40
		received := []map[string]any{}
		draft := drafting(t, &received, proposing(b))
		o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
			if len(r.Tools) == 0 {
				return completion.Result{}, true
			}
			return draft(r)
		})
		event := groundedTask(t, o)
		keptActive(t, store, event.RunID, "task_budget")
	})
	t.Run("cancellation", func(t *testing.T) {
		t.Parallel()
		var c *TaskController
		cancelled := make(chan struct{}, 1)
		o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
			if len(r.Tools) == 0 {
				c.mu.Lock()
				id := c.task.id
				c.mu.Unlock()
				if _, err := c.Cancel(id); err != nil {
					t.Error(err)
				}
				cancelled <- struct{}{}
			}
			return completion.Result{}, false
		})
		c = NewTaskController(context.Background(), o)
		event, err := c.Start(context.Background(), TaskRequest{Task: "Draft supplied notes", Parameters: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-cancelled:
		case <-time.After(2 * time.Second):
			t.Fatalf("never cancelled: %+v", event)
		}
		finishCallerTask(t, c, event.TaskID)
		final, _ := c.Get(event.TaskID)
		keptActive(t, store, final.RunID, "caller_cancelled")
	})
	t.Run("evidence bound", func(t *testing.T) {
		t.Parallel()
		b := registeredToolBlueprint("sorter", registeredSortTool())
		large := b.Nodes[1].Body.(Step)
		large.Input = map[string]any{"items": []any{strings.Repeat("x", 5000)}}
		b.Nodes[1].Body = large
		received := []map[string]any{}
		o, store, _ := groundingFixture(t, drafting(t, &received, proposing(b)))
		registerSort(t, o)
		event := groundedTask(t, o)
		keptActive(t, store, event.RunID, "evidence_bound")
	})
}

func TestExternalFailureSeparatesOutageAndBudgetFromTheProcessOwnFault(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"model_unavailable", "model_rate_limited", "model_budget_refused", "graph_unavailable", "script_sandbox_unavailable", "task_budget"} {
		if !externalFailure(code, nil) {
			t.Errorf("%s counts against the process", code)
		}
	}
	for _, code := range []string{"invalid_binding", "invalid_output", "no_answer", "visit_limit", "judgement_limit", "dispatch_limit", "script_failed", "script_timeout"} {
		if externalFailure(code, []taskCodeTool{{Outcome: "script_failed"}, {Outcome: "script_timeout"}}) {
			t.Errorf("%s does not count against the process", code)
		}
	}
}

type unwritableStatusStore struct{ *operatorFixtureStore }

func (s unwritableStatusStore) SetTaskStatus(ctx context.Context, id int64, status string) error {
	if status == "failed" {
		return errors.New("fixture status failure")
	}
	return s.operatorFixtureStore.SetTaskStatus(ctx, id, status)
}

func TestFailedWithdrawalEndsTask(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		wrap func(*operatorFixtureStore) OperatorStore
		code string
	}{
		{"rejection not recorded", func(s *operatorFixtureStore) OperatorStore { return unrecordedRejectionStore{s} }, "feedback_unknown"},
		{"status not written", func(s *operatorFixtureStore) OperatorStore { return unwritableStatusStore{s} }, "registry_unavailable"},
		{"status not confirmed", func(s *operatorFixtureStore) OperatorStore { return unconfirmedWithdrawalStore{s} }, "registry_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			received := []map[string]any{}
			o, store, _ := groundingFixture(t, drafting(t, &received, proposing(exporting("nothing")), proposing(generatedFixtureBlueprint())))
			o.Store = test.wrap(store)
			event := groundedTask(t, o)
			receipt, _ := storedReceiptOf(t, store, event.RunID)
			if event.Outcome != "failed" || event.Error == nil || event.Error.Code != test.code || len(received) != 1 {
				t.Fatalf("the task went on: %+v drafts=%d", event, len(received))
			}
			if got := entries(receipt.Failures); got != "execution invalid_binding summarize, control "+test.code+" run_child" {
				t.Fatalf("got %q", got)
			}
		})
	}
}

type failingReads struct {
	*operatorFixtureStore
	node   int64
	recall error
	failed *int
}

func (s failingReads) OperatorNode(ctx context.Context, id int64) (RegistryNode, bool, error) {
	if id == s.node {
		*s.failed++
		return RegistryNode{}, false, errors.New("fixture graph outage")
	}
	return s.operatorFixtureStore.OperatorNode(ctx, id)
}

func (s failingReads) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	if s.recall != nil {
		*s.failed++
		return nil, s.recall
	}
	return []loop.Candidate{{ID: s.node, Similarity: 1}}, nil
}

func reading(tool Tool, input map[string]any) Blueprint {
	b := generatedFixtureBlueprint()
	b.Entry = "read"
	b.Nodes = []DraftNode{
		{Symbol: "reader", Type: "process-tool", Name: "reader", Body: tool},
		{Symbol: "read", Type: "process-step", Name: "read", Body: Step{Version: 2, Key: "read", Kind: "action", Input: input, Exports: map[string]any{"answer": observed("value.content")}}},
		b.Nodes[2],
	}
	b.Edges = []DraftEdge{{From: "reader", To: "read", Role: "tool"}, {From: "read", To: "finish", Default: true}}
	return b
}

func releaseTools(t *testing.T, o *Operator, store *operatorFixtureStore, tools ...Tool) {
	t.Helper()
	p := &o.Profile
	p.Catalogue = append(p.Catalogue, tools...)
	body, _ := json.Marshal(p.Catalogue)
	manifest, err := o.handbookManifest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for i, doc := range p.Documentation {
		if doc.Role != "tools" {
			continue
		}
		p.Documentation[i].SHA256 = Hash(string(body))
		_ = store.SetProcessContent(context.Background(), doc.ID, string(body))
		for j := range manifest.Members {
			if manifest.Members[j].Role == "tools" {
				manifest.Members[j].Source.SHA256 = Hash(string(body))
			}
		}
	}
	raw, _ := json.Marshal(manifest)
	_ = store.SetProcessContent(context.Background(), p.LocalManifest.ID, string(raw))
	p.LocalManifest.SHA256, p.SourceRelease.SHA256 = Hash(string(raw)), Hash(string(raw))
}

func TestChildReadFailureWithdrawsNewProcessOnlyWithoutGraphOutage(t *testing.T) {
	t.Parallel()
	read := Tool{Version: 2, Name: "read_node", Description: "Read scoped source", Builtin: "read_node", Schema: objectSchema(map[string]Schema{"id": {Type: "integer"}}, "id")}
	recall := Tool{Version: 2, Name: "recall_bounded", Description: "Read bounded source", Builtin: "recall_bounded", Schema: objectSchema(map[string]Schema{"query": {Type: "string"}, "maxBytes": {Type: "integer"}}, "query", "maxBytes")}
	for _, test := range []struct {
		name    string
		tool    Tool
		missing bool
		down    bool
		recall  error
		kept    bool
		fixture func(*testing.T, func(completion.Request) (completion.Result, bool)) (*Operator, *operatorFixtureStore, *int)
	}{
		{"node read outage", read, false, true, nil, true, groundingFixture},
		{"recall outage", recall, false, false, errors.New("fixture graph outage"), true, groundingFixture},
		{"outage rereading a recalled node", recall, false, true, nil, true, groundingFixture},
		{"node that does not exist", read, true, false, nil, false, groundingFixture},
		{"recall the graph rejects", recall, false, false, loop.ErrGraphRejected, false, groundingFixture},
		{"node read outage in ungrounded mode", read, false, true, nil, false, operatorFixture},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			received := []map[string]any{}
			proposals := []Proposal{{}, proposing(generatedFixtureBlueprint())}
			o, store, _ := test.fixture(t, drafting(t, &received, proposals...))
			releaseTools(t, o, store, read, recall)
			id, err := store.CreateTaskNode(context.Background(), "document", "Public capacity", o.Profile.DataRoots[0], 0)
			if err != nil {
				t.Fatal(err)
			}
			input := map[string]any{"id": id}
			if test.tool.Name == "recall_bounded" {
				input = map[string]any{"query": "capacity", "maxBytes": 2048}
			}
			if test.missing {
				input = map[string]any{"id": 999999}
			}
			proposals[0] = proposing(reading(test.tool, input))
			if !o.grounded {
				for _, proposal := range proposals {
					delete(proposal.Blueprint.Inputs, "clarifications")
				}
			}
			failed := 0
			reads := failingReads{operatorFixtureStore: store, recall: test.recall, failed: &failed}
			if test.down {
				reads.node = id
			}
			o.Store = reads
			var receipt taskReceipt
			if o.grounded {
				receipt, _ = storedReceiptOf(t, store, groundedTask(t, o).RunID)
			} else {
				_, receipt, _ = runReceipt(t, o, store)
			}
			if len(receipt.Failures) != 1 || receipt.Failures[0].Code != "invalid_binding" || receipt.Failures[0].Step != "read" || (failed > 0) == test.missing {
				t.Fatalf("failed=%d failures=%+v", failed, receipt.Failures)
			}
			want := map[string]int{"failed": 1, "active": 1}
			if test.kept {
				want = map[string]int{"active": 2}
			}
			if got := descriptorStatuses(store); !reflect.DeepEqual(got, want) {
				t.Fatalf("statuses=%v failures=%+v", got, receipt.Failures)
			}
		})
	}
}

func TestFailedGenerationLeavesTheLastFailure(t *testing.T) {
	t.Parallel()
	o, _, _ := operatorFixture(t, nil)
	scope := newTaskScope(o)
	scope.attempt = taskFailure{Stage: "publication"}
	scope.failOperation(context.Background(), failure("invalid_proposal", "refused draft"))
	scope.attempt = taskFailure{Stage: "generation"}
	scope.failOperation(context.Background(), failure("no_answer", "generator silent"))
	want := map[string]any{"stage": "publication", "code": "invalid_proposal", "message": "refused draft"}
	if len(scope.failures) != 2 || !reflect.DeepEqual(scope.lastFailure, want) {
		t.Fatalf("last=%v failures=%+v", scope.lastFailure, scope.failures)
	}
}

func TestUngroundedFailedRunStillWithdraws(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		leaf error
		code string
	}{
		{"reused process without an answer", nil, "no_answer"},
		{"reused process during a model outage", errors.New("fixture model outage"), "model_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			failing := false
			o, store, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
				return completion.Result{}, failing && test.leaf == nil && len(r.Tools) == 0
			})
			first, _, _ := runReceipt(t, o, store)
			if first.Outcome != "answered" {
				t.Fatalf("the reused process never worked: %+v", first)
			}
			failing = true
			if test.leaf != nil {
				failingLeaf(o, test.leaf)
			}
			second, receipt, _ := runReceipt(t, o, store)
			if second.Usage.Generations != 0 || len(receipt.Failures) == 0 || receipt.Failures[0].Code != test.code {
				t.Fatalf("no failed reuse: %+v failures=%+v", second, receipt.Failures)
			}
			if got := descriptorStatuses(store); !reflect.DeepEqual(got, map[string]int{"failed": 1}) || rejections(store) != 1 {
				t.Fatalf("statuses=%v rejections=%d", got, rejections(store))
			}
		})
	}
}

func TestUngroundedUnrecordedRejectionDoesNotEndTask(t *testing.T) {
	t.Parallel()
	received := []map[string]any{}
	first, second := proposing(exporting("nothing")), proposing(generatedFixtureBlueprint())
	delete(first.Blueprint.Inputs, "clarifications")
	delete(second.Blueprint.Inputs, "clarifications")
	o, store, _ := operatorFixture(t, drafting(t, &received, first, second))
	o.Store = unrecordedRejectionStore{store}
	result, receipt, _ := runReceipt(t, o, store)
	if result.Outcome != "answered" || len(received) != 2 {
		t.Fatalf("result=%+v drafts=%d failures=%+v", result, len(received), receipt.Failures)
	}
}

func TestUngroundedBlankAnswerIsAFailure(t *testing.T) {
	t.Parallel()
	received := []map[string]any{}
	first, second := proposing(answering("  ")), proposing(generatedFixtureBlueprint())
	delete(first.Blueprint.Inputs, "clarifications")
	delete(second.Blueprint.Inputs, "clarifications")
	o, store, _ := operatorFixture(t, drafting(t, &received, first, second))
	_, receipt, _ := runReceipt(t, o, store)
	want := map[string]any{"stage": "execution", "code": "invalid_output", "message": "workflow answer is blank", "step": "finish"}
	if len(received) != 2 || !reflect.DeepEqual(received[1], want) || len(receipt.Failures) != 1 {
		t.Fatalf("received=%v failures=%+v", received, receipt.Failures)
	}
}
