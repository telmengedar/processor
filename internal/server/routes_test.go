package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type stubGraph struct {
	anchor     loop.Anchor
	found      bool
	nodeErr    error
	candidates []loop.Candidate
	recallErr  error

	writeReceipt loop.WriteReceipt

	recallSeq []stubRecallResponse
	recallIdx *int
}

type stubRecallResponse struct {
	candidates []loop.Candidate
	err        error
}

func (s stubGraph) Node(context.Context, int64, loop.Filter) (loop.Anchor, bool, error) {
	return s.anchor, s.found, s.nodeErr
}

func (s stubGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	if s.recallIdx != nil {
		i := *s.recallIdx
		*s.recallIdx++
		if i < len(s.recallSeq) {
			return s.recallSeq[i].candidates, s.recallSeq[i].err
		}
	}
	return s.candidates, s.recallErr
}

func (s stubGraph) WriteRun(context.Context, loop.Record) loop.WriteReceipt {
	return s.writeReceipt
}

type stubModel struct {
	results []loop.JudgeResult
	err     error

	derivedText string
	deriveErr   error

	calls int
}

func (s *stubModel) Derive(context.Context, string, int, bool) (loop.DeriveResult, error) {
	return loop.DeriveResult{Text: s.derivedText}, s.deriveErr
}

func (s *stubModel) Judge(_ context.Context, in loop.JudgeInput) (loop.JudgeResult, error) {
	if s.err != nil {
		return loop.JudgeResult{}, s.err
	}
	if len(s.results) == 0 {
		return loop.JudgeResult{Reason: loop.Answered, RawReason: "stop"}, nil
	}
	idx := s.calls
	if idx >= len(s.results) {
		idx = len(s.results) - 1
	}
	s.calls++
	if len(in.Offered) == 0 {
		return withoutToolRequest(s.results[idx]), nil
	}
	return s.results[idx], nil
}

func withoutToolRequest(result loop.JudgeResult) loop.JudgeResult {
	if result.Reason != loop.WantsRecall && result.Reason != loop.WantsWrite {
		return result
	}
	return loop.JudgeResult{Answer: result.Answer, Reason: loop.Answered, RawReason: "stop", Usage: result.Usage}
}

func fixedSystem(text string) func([]string, bool, bool, loop.Form, loop.ResponseMode) string {
	return func([]string, bool, bool, loop.Form, loop.ResponseMode) string { return text }
}

func newTestTurn(graph loop.GraphPort) *loop.Turn {
	return loop.NewTurn(graph, &stubModel{}, nil, fixedSystem("system text"), "test-model", testLogger())
}

func TestHealth(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/health", nil)

	NewHandlerWithRuns(context.Background(), newTestTurn(stubGraph{}), nil).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want %q", ct, "application/json")
	}
	if body := rec.Body.String(); body != `{"status":"ok"}` {
		t.Fatalf("body = %q, want %q", body, `{"status":"ok"}`)
	}
}

func TestHandleHealth_WithAnEngine_NamesTheSandbox(t *testing.T) {
	t.Parallel()

	for mode, want := range map[string]string{"": "landlock", "sealed": "sealed"} {
		engine := &process.Engine{Python: process.Python{Sandbox: mode}}
		rec := httptest.NewRecorder()
		NewHandlerWithRuns(context.Background(), newTestTurn(stubGraph{}), nil, engine).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if body := rec.Body.String(); body != `{"status":"ok","sandbox":"`+want+`"}` {
			t.Fatalf("%q: body = %s", mode, body)
		}
	}
}

func TestHealthOfAStampedTurnCarriesTheBuild(t *testing.T) {
	t.Parallel()

	turn := newTestTurn(stubGraph{})
	turn.Build = buildSentinel
	rec := httptest.NewRecorder()

	NewHandlerWithRuns(context.Background(), turn, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want %q", ct, "application/json")
	}
	want := `{"status":"ok","build":"` + buildSentinel + `"}`
	if body := rec.Body.String(); body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
}

func TestHealthUnregisteredPath(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/nope", nil)

	NewHandlerWithRuns(context.Background(), newTestTurn(stubGraph{}), nil).ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestHealthWrongMethod(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/health", nil)

	NewHandlerWithRuns(context.Background(), newTestTurn(stubGraph{}), nil).ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
	if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("Allow = %q, want %q", allow, "GET, HEAD")
	}
}

func postRuns(t *testing.T, turn *loop.Turn, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postRunsAt(t, context.Background(), turn, "/runs", body)
}

func postRunsVerbose(t *testing.T, turn *loop.Turn, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postRunsAt(t, context.Background(), turn, "/runs?verbose=true", body)
}

func postRunsAt(t *testing.T, ctx context.Context, turn *loop.Turn, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewBufferString(body)).WithContext(ctx)
	NewHandlerWithRuns(context.Background(), turn, nil).ServeHTTP(rec, req)
	return rec
}

func postRunsWithContext(t *testing.T, ctx context.Context, turn *loop.Turn, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postRunsAt(t, ctx, turn, "/runs", body)
}

type deadlineGraph struct {
	nodeDeadline time.Time
	nodeBounded  bool
	writeBounded bool
}

func (g *deadlineGraph) Node(ctx context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	g.nodeDeadline, g.nodeBounded = ctx.Deadline()
	return loop.Anchor{ID: id, Type: "documentation", Name: "Subject", Substance: "anchor body"}, true, nil
}

func (g *deadlineGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, nil
}

func (g *deadlineGraph) WriteRun(ctx context.Context, _ loop.Record) loop.WriteReceipt {
	_, g.writeBounded = ctx.Deadline()
	return loop.WriteReceipt{State: loop.Stored, NodeID: 999}
}

type blockingGraph struct{ runContextEnded bool }

func (g *blockingGraph) Node(ctx context.Context, _ int64, _ loop.Filter) (loop.Anchor, bool, error) {
	select {
	case <-ctx.Done():
		g.runContextEnded = true
		return loop.Anchor{}, false, ctx.Err()
	case <-time.After(5 * time.Second):
		return loop.Anchor{}, false, errors.New("literal: the run context outlived the caller")
	}
}

func (g *blockingGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, nil
}

func (g *blockingGraph) WriteRun(context.Context, loop.Record) loop.WriteReceipt {
	return loop.WriteReceipt{State: loop.NotStored}
}

type runRecordWire struct {
	Input           string   `json:"input"`
	Subject         int64    `json:"subject"`
	Query           string   `json:"query"`
	Queries         []string `json:"queries"`
	DerivationError string   `json:"derivationError"`
	InputNotPhrase  string   `json:"inputNotPhrase"`
	Anchor          struct {
		ID          int64  `json:"id"`
		Type        string `json:"type"`
		Name        string `json:"name"`
		Size        int    `json:"size"`
		ContentHash string `json:"contentHash"`
	} `json:"anchor"`
	Candidates []struct {
		Rank        int     `json:"rank"`
		ID          int64   `json:"id"`
		Type        string  `json:"type"`
		Name        string  `json:"name"`
		Similarity  float64 `json:"similarity"`
		Size        int     `json:"size"`
		ContentHash string  `json:"contentHash"`
		Included    bool    `json:"included"`
		CutReason   string  `json:"cutReason,omitempty"`
	} `json:"candidates"`
	Block string `json:"block"`

	Answer    string `json:"answer"`
	Model     string `json:"model"`
	ToolCalls []struct {
		Query   string `json:"query"`
		Error   string `json:"error"`
		Results []struct {
			Rank        int     `json:"rank"`
			ID          int64   `json:"id"`
			Type        string  `json:"type"`
			Name        string  `json:"name"`
			Similarity  float64 `json:"similarity"`
			Size        int     `json:"size"`
			ContentHash string  `json:"contentHash"`
			Included    bool    `json:"included"`
			CutReason   string  `json:"cutReason,omitempty"`
		} `json:"results"`
	} `json:"toolCalls"`
	ModelCalls   int  `json:"modelCalls"`
	CapReached   bool `json:"capReached"`
	ReservedCall struct {
		State string `json:"state"`
		Error string `json:"error,omitempty"`
	} `json:"reservedCall"`
	Usage []*struct {
		InTokens  int `json:"inTokens"`
		OutTokens int `json:"outTokens"`
	} `json:"usage"`
	StopReason struct {
		Reason string `json:"reason"`
		Raw    string `json:"raw"`
	} `json:"stopReason"`
	Written struct {
		State  string `json:"state"`
		NodeID int64  `json:"nodeId"`
	} `json:"written"`
	Limits struct {
		CandidateLimit          int `json:"candidateLimit"`
		AssemblyByteBudget      int `json:"assemblyByteBudget"`
		SupplementaryByteBudget int `json:"supplementaryByteBudget"`
		MaxModelCalls           int `json:"maxModelCalls"`
		DerivationBudget        int `json:"derivationBudget"`
		JudgementBudget         int `json:"judgementBudget"`
	} `json:"limits"`
	Sampling struct {
		Temperature *float64 `json:"temperature"`
		TopP        *float64 `json:"topP"`
	} `json:"sampling"`
}

func TestRunsReturns200WithTheAssembledRecordOnSuccess(t *testing.T) {
	t.Parallel()

	turn := newTestTurn(stubGraph{
		anchor: loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"},
		found:  true,
		candidates: []loop.Candidate{
			{ID: 7, Type: "task", Name: "Cand", Similarity: 0.5, Substance: "candidate body"},
		},
	})

	rec := postRunsVerbose(t, turn, `{"input":"what is going on","subject":42}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	assertDeclaresJSONInUTF8(t, rec.Result().Header.Get("Content-Type"))

	var got runRecordWire
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	if got.Subject != 42 {
		t.Fatalf("record.Subject = %d, want 42", got.Subject)
	}
	if got.Query != "what is going on" {
		t.Fatalf("record.Query = %q, want the input verbatim", got.Query)
	}
	if len(got.Candidates) != 1 {
		t.Fatalf("record.Candidates has %d entries, want 1", len(got.Candidates))
	}
	if got.Block == "" {
		t.Fatal("record.Block is empty, want the assembled context")
	}
	if got.Anchor.ContentHash == "" {
		t.Fatal("record.anchor.contentHash is empty under the literal JSON tag, want it populated")
	}
	if got.Candidates[0].ContentHash == "" {
		t.Fatal("record.candidates[0].contentHash is empty under the literal JSON tag, want it populated")
	}
	if got.Candidates[0].Similarity != 0.5 {
		t.Fatalf("record.candidates[0].similarity = %v, want %v — not zeroed", got.Candidates[0].Similarity, 0.5)
	}
}

func TestRunsRecordWireCarriesUnitBFields(t *testing.T) {
	t.Parallel()

	graph := stubGraph{
		anchor:       loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"},
		found:        true,
		candidates:   []loop.Candidate{{ID: 7, Type: "task", Name: "Cand", Similarity: 0.9, Content: "candidate body", Substance: "candidate body"}},
		writeReceipt: loop.WriteReceipt{State: loop.Stored, NodeID: 4242},
	}
	temperature := 0.4
	topP := 0.91
	model := &stubModel{results: []loop.JudgeResult{
		{Reason: loop.WantsRecall, RawReason: "tool_calls", RecallQuery: "the missing thing"},
		{
			Answer:    "the final answer",
			Reason:    loop.Answered,
			RawReason: "stop",
			Usage:     &loop.Usage{InTokens: 11, OutTokens: 22},
			Sampling:  loop.Sampling{Temperature: &temperature, TopP: &topP},
		},
	}}
	turn := loop.NewTurn(graph, model, nil, fixedSystem("system text"), "test-model-id", testLogger())

	rec := postRunsVerbose(t, turn, `{"input":"what is going on","subject":42}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got runRecordWire
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}

	if got.Answer != "the final answer" {
		t.Fatalf("record.answer = %q, want %q", got.Answer, "the final answer")
	}
	if got.Model != "test-model-id" {
		t.Fatalf("record.model = %q, want %q", got.Model, "test-model-id")
	}
	if got.ModelCalls != 2 {
		t.Fatalf("record.modelCalls = %d, want 2", got.ModelCalls)
	}
	if got.CapReached {
		t.Fatal("record.capReached = true, want false — the model answered on the second call")
	}
	if len(got.ToolCalls) != 1 {
		t.Fatalf("record.toolCalls has %d entries, want 1", len(got.ToolCalls))
	}
	if got.ToolCalls[0].Query != "the missing thing" {
		t.Fatalf("record.toolCalls[0].query = %q, want %q", got.ToolCalls[0].Query, "the missing thing")
	}
	if len(got.ToolCalls[0].Results) != 1 || got.ToolCalls[0].Results[0].ID != 7 || got.ToolCalls[0].Results[0].Similarity != 0.9 {
		t.Fatalf("record.toolCalls[0].results = %+v, want [{7 0.9 ...}]", got.ToolCalls[0].Results)
	}
	if !got.ToolCalls[0].Results[0].Included {
		t.Fatal("record.toolCalls[0].results[0].included = false, want true — the tiny fixture body is well under SupplementaryByteBudget")
	}
	if got.ToolCalls[0].Results[0].ContentHash == "" {
		t.Fatal("record.toolCalls[0].results[0].contentHash is empty, want it populated — a supplementary result carries the same disposition columns as an assembly candidate")
	}
	if got.ToolCalls[0].Results[0].Rank != 1 {
		t.Fatalf("record.toolCalls[0].results[0].rank = %d, want 1", got.ToolCalls[0].Results[0].Rank)
	}
	if got.ToolCalls[0].Results[0].Type != "task" {
		t.Fatalf("record.toolCalls[0].results[0].type = %q, want %q", got.ToolCalls[0].Results[0].Type, "task")
	}
	if got.ToolCalls[0].Results[0].Name != "Cand" {
		t.Fatalf("record.toolCalls[0].results[0].name = %q, want %q", got.ToolCalls[0].Results[0].Name, "Cand")
	}
	if got.ToolCalls[0].Results[0].Size != len("candidate body") {
		t.Fatalf("record.toolCalls[0].results[0].size = %d, want %d", got.ToolCalls[0].Results[0].Size, len("candidate body"))
	}
	if len(got.Usage) != 2 {
		t.Fatalf("record.usage has %d entries, want 2 (one per model call)", len(got.Usage))
	}
	if got.Usage[0] != nil {
		t.Fatalf("record.usage[0] = %+v, want nil — the first (WantsRecall) call reported no usage", got.Usage[0])
	}
	if got.Usage[1] == nil || got.Usage[1].InTokens != 11 || got.Usage[1].OutTokens != 22 {
		t.Fatalf("record.usage[1] = %+v, want {11 22}", got.Usage[1])
	}
	if got.StopReason.Reason != "answered" || got.StopReason.Raw != "stop" {
		t.Fatalf("record.stopReason = %+v, want {answered stop}", got.StopReason)
	}
	if got.Written.State != "stored" {
		t.Fatalf("written.state = %q, want %q", got.Written.State, "stored")
	}
	if got.Written.NodeID != 4242 {
		t.Fatalf("written.nodeId = %d, want 4242", got.Written.NodeID)
	}
	wantLimits := struct {
		CandidateLimit          int
		AssemblyByteBudget      int
		SupplementaryByteBudget int
		MaxModelCalls           int
		DerivationBudget        int
		JudgementBudget         int
	}{loop.CandidateLimit, 60_000, 20_000, 6, 0, 0}
	if got.Limits.CandidateLimit != wantLimits.CandidateLimit ||
		got.Limits.AssemblyByteBudget != wantLimits.AssemblyByteBudget ||
		got.Limits.SupplementaryByteBudget != wantLimits.SupplementaryByteBudget ||
		got.Limits.MaxModelCalls != wantLimits.MaxModelCalls ||
		got.Limits.DerivationBudget != wantLimits.DerivationBudget ||
		got.Limits.JudgementBudget != wantLimits.JudgementBudget {
		t.Fatalf("record.limits = %+v, want %+v", got.Limits, wantLimits)
	}
	for _, key := range []string{"derivationBudget", "judgementBudget", "answeringBudget"} {
		if strings.Contains(rec.Body.String(), key) {
			t.Fatalf("the response states %q for a run that sent no output limit; body=%s", key, rec.Body.String())
		}
	}
	if got.Sampling.Temperature == nil || *got.Sampling.Temperature != 0.4 {
		t.Fatalf("record.sampling.temperature = %v, want a pointer to 0.4", got.Sampling.Temperature)
	}
	if got.Sampling.TopP == nil || *got.Sampling.TopP != 0.91 {
		t.Fatalf("record.sampling.topP = %v, want a pointer to 0.91 under the literal JSON tag", got.Sampling.TopP)
	}
}

func TestRunsRecordWireCarriesTheFailurePathFields(t *testing.T) {
	t.Parallel()

	graph := stubGraph{
		anchor: loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"},
		found:  true,
		recallSeq: []stubRecallResponse{
			{candidates: []loop.Candidate{{ID: 7, Type: "task", Name: "Cand", Similarity: 0.5, Substance: "candidate body"}}},
			{err: errors.New("literal: 500 from graph")},
		},
		recallIdx:    new(int),
		writeReceipt: loop.WriteReceipt{State: loop.NotStored},
	}
	model := &stubModel{results: []loop.JudgeResult{
		{Reason: loop.WantsRecall, RawReason: "tool_calls", RecallQuery: "the missing budget row"},
		{Reason: loop.WantsRecall, RawReason: "tool_calls", RecallQuery: "final desperate query", ToolError: "tool arguments could not be parsed: unexpected token"},
		{Reason: loop.WantsRecall, RawReason: "tool_calls", RecallQuery: "the query the reserved call never got to make", ToolError: "tool arguments could not be parsed: the malformed request no call was left to carry"},
	}}
	turn := loop.NewTurn(graph, model, nil, fixedSystem("system text"), "test-model", testLogger())

	rec := postRunsVerbose(t, turn, `{"input":"what is going on","subject":42}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got runRecordWire
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}

	if got.ModelCalls != 3 {
		t.Fatalf("record.modelCalls = %d, want 3 — a failed recall, a refused malformed request, and the call the refusal reserved for answering", got.ModelCalls)
	}
	if got.CapReached {
		t.Fatal("record.capReached = true, want false — the refusal reserved the last call, not the call budget")
	}
	if len(got.ToolCalls) != 2 {
		t.Fatalf("record.toolCalls has %d entries, want 2 — the reserved call is offered no tool, so it contributes no round", len(got.ToolCalls))
	}
	if got.ReservedCall.State != "completed" {
		t.Fatalf("record.reservedCall.state = %q, want %q — a reader must be able to tell a reserved call that ran from one that never happened", got.ReservedCall.State, "completed")
	}
	if got.ToolCalls[0].Query != "the missing budget row" {
		t.Fatalf("record.toolCalls[0].query = %q, want %q", got.ToolCalls[0].Query, "the missing budget row")
	}
	if got.ToolCalls[0].Error != "literal: 500 from graph" {
		t.Fatalf("record.toolCalls[0].error = %q, want the recall's own cause %q", got.ToolCalls[0].Error, "literal: 500 from graph")
	}
	if got.ToolCalls[1].Error != "tool arguments could not be parsed: unexpected token" {
		t.Fatalf("record.toolCalls[1].error = %q, want %q", got.ToolCalls[1].Error, "tool arguments could not be parsed: unexpected token")
	}
	const malformedRoundWire = `"error":"tool arguments could not be parsed: unexpected token","results":[]`
	if !strings.Contains(rec.Body.String(), malformedRoundWire) {
		t.Fatalf("body does not contain %q — a round that reached no rows must serialise its results as [] not null; body=%s", malformedRoundWire, rec.Body.String())
	}
	if got.Written.State != "notStored" {
		t.Fatalf("written.state = %q, want %q — the closed vocabulary names the fate, no free text", got.Written.State, "notStored")
	}
	if got.Written.NodeID != 0 {
		t.Fatalf("written.nodeId = %d, want 0 — no node holds the record", got.Written.NodeID)
	}
	const wantReceiptWire = `"written":{"state":"notStored"}`
	if !strings.Contains(rec.Body.String(), wantReceiptWire) {
		t.Fatalf("body does not contain %s — the receipt names the fate and carries nothing else; body=%s", wantReceiptWire, rec.Body.String())
	}
}

func TestRunsRecordWireCarriesCapReachedTrueOnATurnThatRunsToTheCap(t *testing.T) {
	t.Parallel()

	row := loop.Candidate{ID: 7, Type: "task", Name: "Cand", Similarity: 0.5, Substance: "candidate body"}
	failing := 0
	graph := stubGraph{
		anchor:     loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"},
		found:      true,
		candidates: []loop.Candidate{row},
		recallSeq:  []stubRecallResponse{{candidates: []loop.Candidate{row}}},
		recallIdx:  &failing,
		recallErr:  errors.New("literal: graph unreachable"),
	}
	results := make([]loop.JudgeResult, 0, loop.MaxModelCalls)
	for i := range loop.MaxModelCalls - 1 {
		results = append(results, loop.JudgeResult{Reason: loop.WantsRecall, RawReason: "tool_calls", RecallQuery: fmt.Sprintf("query %d", i)})
	}
	results = append(results, loop.JudgeResult{Answer: "final", Reason: loop.Answered, RawReason: "stop"})
	turn := loop.NewTurn(graph, &stubModel{results: results}, nil, fixedSystem("system text"), "test-model", testLogger())

	rec := postRunsVerbose(t, turn, `{"input":"what is going on","subject":42}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got runRecordWire
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}

	if got.ModelCalls != loop.MaxModelCalls || len(got.ToolCalls) != loop.MaxModelCalls-1 {
		t.Fatalf("test setup error: %d model calls and %d rounds, want %d and %d: transport-failed recalls do not reserve, so the turn runs to the cap", got.ModelCalls, len(got.ToolCalls), loop.MaxModelCalls, loop.MaxModelCalls-1)
	}
	if !got.CapReached {
		t.Fatal("record.capReached = false, want true — the turn's last call was reserved because the call budget was spent")
	}
	if !strings.Contains(rec.Body.String(), `"capReached":true`) {
		t.Fatalf("body does not contain %q — the wire key is what stored records and every reader outside this module read; body=%s", `"capReached":true`, rec.Body.String())
	}
	if got.ReservedCall.State != "completed" {
		t.Fatalf("record.reservedCall.state = %q, want %q", got.ReservedCall.State, "completed")
	}
}

func TestRunsToolCallsResultsCutReasonIsPopulatedAtTheWireLevel(t *testing.T) {
	t.Parallel()

	smallHit := loop.Candidate{ID: 7, Type: "task", Name: "Small", Similarity: 0.9, Substance: "small body"}
	largeHit := loop.Candidate{ID: 8, Type: "task", Name: "Large", Similarity: 0.9, Substance: strings.Repeat("x", 21_000)}
	next := 0
	graph := stubGraph{
		anchor:    loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"},
		found:     true,
		recallSeq: []stubRecallResponse{{candidates: []loop.Candidate{smallHit}}, {candidates: []loop.Candidate{smallHit, largeHit}}},
		recallIdx: &next,
	}
	model := &stubModel{results: []loop.JudgeResult{
		{Reason: loop.WantsRecall, RawReason: "tool_calls", RecallQuery: "q"},
		{Answer: "final", Reason: loop.Answered, RawReason: "stop"},
	}}
	turn := loop.NewTurn(graph, model, nil, fixedSystem("system text"), "test-model", testLogger())

	rec := postRunsVerbose(t, turn, `{"input":"what is going on","subject":42}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got runRecordWire
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	if len(got.ToolCalls) != 1 || len(got.ToolCalls[0].Results) != 2 {
		t.Fatalf("record.toolCalls = %+v, want 1 round with 2 rows", got.ToolCalls)
	}
	small, large := got.ToolCalls[0].Results[0], got.ToolCalls[0].Results[1]
	if !small.Included || small.CutReason != "" {
		t.Fatalf("record.toolCalls[0].results[0] = %+v, want the small hit admitted with no cut reason", small)
	}
	if large.Included {
		t.Fatal("record.toolCalls[0].results[1].included = true, want false — the 21,000-byte hit exceeds SupplementaryByteBudget (20,000)")
	}
	if large.CutReason == "" {
		t.Fatal("record.toolCalls[0].results[1].cutReason is empty at the wire level, want it populated")
	}
}

func TestRunsQueryReachesTheLoopVerbatim(t *testing.T) {
	t.Parallel()

	const rawInput = "  What Is Going ON  "

	turn := newTestTurn(stubGraph{
		anchor: loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"},
		found:  true,
	})

	rec := postRunsVerbose(t, turn, `{"input":"`+rawInput+`","subject":42}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got runRecordWire
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	if got.Input != rawInput {
		t.Fatalf("record.Input = %q, want the request input verbatim %q (not trimmed or lower-cased)", got.Input, rawInput)
	}
	if got.Query != rawInput {
		t.Fatalf("record.Query = %q, want the request input verbatim %q (not trimmed or lower-cased)", got.Query, rawInput)
	}
}

func TestRunsCandidatesIsAnEmptyArrayNeverNullWhenThereAreNone(t *testing.T) {
	t.Parallel()

	turn := newTestTurn(stubGraph{
		anchor: loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"},
		found:  true,
	})

	rec := postRunsVerbose(t, turn, `{"input":"hello","subject":42}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"candidates":[]`) {
		t.Fatalf("body = %s, want it to contain %q, not a null candidates field", rec.Body.String(), `"candidates":[]`)
	}
}

func TestRunsReturns400OnUnparseableBody(t *testing.T) {
	t.Parallel()

	rec := postRuns(t, newTestTurn(stubGraph{}), `{not json`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	assertErrorCode(t, rec, codeInvalidRequest)
}

func TestRunsReturns400OnEmptyInput(t *testing.T) {
	t.Parallel()

	rec := postRuns(t, newTestTurn(stubGraph{}), `{"input":"   ","subject":42}`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	assertErrorCode(t, rec, codeInvalidRequest)
}

func TestRunsReturns400OnMissingSubject(t *testing.T) {
	t.Parallel()

	rec := postRuns(t, newTestTurn(stubGraph{}), `{"input":"hello"}`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	assertErrorCode(t, rec, codeInvalidRequest)
}

func TestRunsReturns400OnNegativeSubject(t *testing.T) {
	t.Parallel()

	rec := postRuns(t, newTestTurn(stubGraph{}), `{"input":"hello","subject":-1}`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	assertErrorCode(t, rec, codeInvalidRequest)
}

func TestRunsReturns400OnOversizedBody(t *testing.T) {
	t.Parallel()

	oversized := `{"input":"` + strings.Repeat("x", 2<<20) + `","subject":42}`
	rec := postRuns(t, newTestTurn(stubGraph{}), oversized)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body length=%d", rec.Code, http.StatusBadRequest, rec.Body.Len())
	}
	assertErrorCode(t, rec, codeInvalidRequest)
}

func TestRunsReturns404WhenSubjectNotFound(t *testing.T) {
	t.Parallel()

	turn := newTestTurn(stubGraph{found: false})
	rec := postRuns(t, turn, `{"input":"hello","subject":999}`)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusNotFound, rec.Body.String())
	}
	assertErrorCode(t, rec, codeSubjectNotFound)
}

func TestRunsReturns502WhenAnchorReadFails(t *testing.T) {
	t.Parallel()

	turn := newTestTurn(stubGraph{nodeErr: errors.New("literal: dial tcp: connection refused")})
	rec := postRuns(t, turn, `{"input":"hello","subject":42}`)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusBadGateway, rec.Body.String())
	}
	assertErrorCode(t, rec, codeGraphUnavailable)
}

func TestRunsReturns502WhenRecallFails(t *testing.T) {
	t.Parallel()

	turn := newTestTurn(stubGraph{
		anchor:    loop.Anchor{ID: 42},
		found:     true,
		recallErr: errors.New("literal: 500 from graph"),
	})
	rec := postRuns(t, turn, `{"input":"hello","subject":42}`)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusBadGateway, rec.Body.String())
	}
	assertErrorCode(t, rec, codeGraphUnavailable)
}

func TestRunsReturns502WithModelUnavailableWhenTheModelCallFails(t *testing.T) {
	t.Parallel()

	graph := stubGraph{anchor: loop.Anchor{ID: 42, Substance: "anchor body"}, found: true}
	turn := loop.NewTurn(graph, &stubModel{err: errors.New("literal: connection reset")}, nil, fixedSystem("system text"), "test-model", testLogger())

	rec := postRuns(t, turn, `{"input":"hello","subject":42}`)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusBadGateway, rec.Body.String())
	}
	assertErrorCode(t, rec, codeModelUnavailable)
}

func TestRuns_ModelRefusesThePromptAsTooLong_Answers422ModelContextExceeded(t *testing.T) {
	t.Parallel()

	graph := stubGraph{anchor: loop.Anchor{ID: 42, Substance: "anchor body"}, found: true}
	turn := loop.NewTurn(graph, &stubModel{err: fmt.Errorf("ollama: model=m: %w", completion.ErrModelContextExceeded)}, nil, fixedSystem("system text"), "test-model", testLogger())

	rec := postRuns(t, turn, `{"input":"hello","subject":42}`)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusUnprocessableEntity, rec.Body.String())
	}
	assertErrorCode(t, rec, codeContextExceeded)
	const want = "the prompt is longer than the model's context window: ollama: model=m: model context window exceeded"
	var envelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil || envelope.Error.Message != want {
		t.Fatalf("message = %q, want %q (decode: %v)", envelope.Error.Message, want, err)
	}
}

func assertErrorCode(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()

	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error envelope: %v; body=%s", err, rec.Body.String())
	}
	if envelope.Error.Code != want {
		t.Fatalf("error.code = %q, want %q", envelope.Error.Code, want)
	}
	if envelope.Error.Message == "" {
		t.Fatal("error.message is empty")
	}
	assertDeclaresJSONInUTF8(t, rec.Result().Header.Get("Content-Type"))
}

func TestRunsReturns504WhenTheRunContextExpiresBeforeAnAnswerExists(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	graph := &blockingGraph{}
	rec := postRunsWithContext(t, ctx, newTestTurn(graph), `{"input":"hello","subject":42}`)

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want %d — an expired run is the service hanging up, not an upstream failure, body=%s", rec.Code, http.StatusGatewayTimeout, rec.Body.String())
	}
	assertErrorCode(t, rec, codeRunDeadlineExceeded)
}

func TestRunsDoesNotReport502ForAnExpiredRunEvenThoughAGraphCallCarriedTheExpiry(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	graph := &blockingGraph{}
	rec := postRunsWithContext(t, ctx, newTestTurn(graph), `{"input":"hello","subject":42}`)

	if rec.Code == http.StatusBadGateway {
		t.Fatalf("status = %d — the deadline surfaced disguised as the graph call in flight and was classified by error type; body=%s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error envelope: %v; body=%s", err, rec.Body.String())
	}
	if envelope.Error.Code == codeGraphUnavailable || envelope.Error.Code == codeModelUnavailable {
		t.Fatalf("error.code = %q, want the run's own bound named — reporting our ceiling as an upstream failure sends the caller to fix the wrong thing", envelope.Error.Code)
	}
}

func TestRunsReports502NotTheDeadlineCodeWhenTheCallerMerelyDisconnects(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	graph := &blockingGraph{}
	rec := postRunsWithContext(t, ctx, newTestTurn(graph), `{"input":"hello","subject":42}`)

	if !graph.runContextEnded {
		t.Fatal("the run context outlived the caller's cancellation — the handler's ceiling is not derived from the request's own context")
	}
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d — a cancelled request is not an expired run, body=%s", rec.Code, http.StatusBadGateway, rec.Body.String())
	}
	assertErrorCode(t, rec, codeGraphUnavailable)
}

func parsePackageSources(t *testing.T, fset *token.FileSet) map[string]*ast.File {
	t.Helper()

	return parseDirSources(t, fset, ".")
}

func parseDirSources(t *testing.T, fset *token.FileSet, dir string) map[string]*ast.File {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}

	files := map[string]*ast.File{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		files[name] = file
	}
	return files
}

func packageStringValues(files map[string]*ast.File) map[string]string {
	values := map[string]string{}
	for _, file := range files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
				continue
			}
			for _, spec := range gen.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, ident := range value.Names {
					if i >= len(value.Values) {
						continue
					}
					if literal, ok := stringValueOf(value.Values[i]); ok {
						values[ident.Name] = literal
					}
				}
			}
		}
	}
	return values
}

func stringValueOf(expr ast.Expr) (string, bool) {
	switch node := expr.(type) {
	case *ast.BasicLit:
		if node.Kind != token.STRING {
			return "", false
		}
		unquoted, err := strconv.Unquote(node.Value)
		return unquoted, err == nil
	case *ast.BinaryExpr:
		if node.Op != token.ADD {
			return "", false
		}
		left, leftOK := stringValueOf(node.X)
		right, rightOK := stringValueOf(node.Y)
		return left + right, leftOK && rightOK
	}
	return "", false
}

func envelopeCodes(t *testing.T) []string {
	t.Helper()

	fset := token.NewFileSet()
	files := parsePackageSources(t, fset)
	values := packageStringValues(files)

	var codes []string
	for name, file := range files {
		for _, decl := range file.Decls {
			ast.Inspect(decl, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				callee, ok := call.Fun.(*ast.Ident)
				if !ok || callee.Name != "writeError" || len(call.Args) < 3 {
					return true
				}

				where := fmt.Sprintf("%s:%d", name, fset.Position(call.Args[2].Pos()).Line)
				if literal, ok := stringValueOf(call.Args[2]); ok {
					codes = append(codes, literal)
					return true
				}
				named, ok := call.Args[2].(*ast.Ident)
				if !ok {
					t.Fatalf("%s: the code handed to writeError is neither a name nor a string, so what this endpoint can emit is unreadable here", where)
				}
				literal, resolved := values[named.Name]
				if !resolved {
					t.Fatalf("%s: %s does not resolve to a string declared in this package", where, named.Name)
				}
				codes = append(codes, literal)
				return true
			})
		}
	}

	slices.Sort(codes)
	return slices.Compact(codes)
}

func TestTheErrorEnvelopeCanEmitExactlyEightCodes(t *testing.T) {
	t.Parallel()

	want := []string{"config_not_found", "graph_unavailable", "invalid_config", "invalid_request", "model_context_exceeded", "model_unavailable", "run_deadline_exceeded", "subject_not_found"}

	if got := envelopeCodes(t); !slices.Equal(got, want) {
		t.Fatalf("the envelope can emit %v, want exactly %v — a ninth code is a design decision, not an addition", got, want)
	}
}

func envelopeLeaks(files map[string]*ast.File) (leaks []string, inside int) {
	owned := map[string]bool{"errorEnvelope": true, "errorBody": true}
	for name, file := range files {
		for _, decl := range file.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.TYPE && len(gen.Specs) == 1 && owned[gen.Specs[0].(*ast.TypeSpec).Name.Name] {
				continue
			}
			fn, isFunc := decl.(*ast.FuncDecl)
			writer := isFunc && fn.Name.Name == "writeError"
			ast.Inspect(decl, func(node ast.Node) bool {
				switch n := node.(type) {
				case *ast.Ident:
					if owned[n.Name] {
						if writer {
							inside++
						} else {
							leaks = append(leaks, name+" names the error envelope type "+n.Name+" outside writeError")
						}
					}
				case *ast.Field:
					if !writer && fieldKey(n) == "error" {
						leaks = append(leaks, name+" declares a field that encodes as \"error\"")
					}
				case *ast.KeyValueExpr:
					if key, ok := stringValueOf(n.Key); ok && !writer && strings.EqualFold(key, "error") {
						leaks = append(leaks, name+" builds a map entry keyed \"error\"")
					}
				case *ast.IndexExpr:
					if key, ok := stringValueOf(n.Index); ok && !writer && strings.EqualFold(key, "error") {
						leaks = append(leaks, name+" assigns a map entry keyed \"error\"")
					}
				}
				return true
			})
		}
	}
	slices.Sort(leaks)
	return leaks, inside
}

func fieldKey(field *ast.Field) string {
	if field.Tag != nil {
		if tag, err := strconv.Unquote(field.Tag.Value); err == nil {
			if key, ok := reflect.StructTag(tag).Lookup("json"); ok {
				return strings.ToLower(strings.Split(key, ",")[0])
			}
		}
	}
	if len(field.Names) == 1 {
		return strings.ToLower(field.Names[0].Name)
	}
	return ""
}

func TestNoErrorEnvelopeLeavesTheServerOtherThanThroughWriteError(t *testing.T) {
	t.Parallel()

	leaks, inside := envelopeLeaks(parsePackageSources(t, token.NewFileSet()))
	if inside == 0 {
		t.Fatal("scenario broken: writeError no longer names the envelope types")
	}
	if len(leaks) != 0 {
		t.Fatalf("an error body can reach the wire without writeError, so the code inventories no longer describe the wire: %v", leaks)
	}
}

func TestTheEnvelopeGuardCatchesEveryWayAroundWriteError(t *testing.T) {
	t.Parallel()

	const clean = `package server
type errorEnvelope struct{ Error errorBody ` + "`json:\"error\"`" + ` }
type errorBody struct{ Code string ` + "`json:\"code\"`" + ` }
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeBody(w, status, errorEnvelope{Error: errorBody{Code: code}})
}
`
	cases := map[string]string{
		"literal":           `func handle(w http.ResponseWriter) { writeBody(w, 400, errorEnvelope{}) }`,
		"filled field wise": `func handle(w http.ResponseWriter) { var e errorEnvelope; e.Error.Code = "x"; writeBody(w, 400, e) }`,
		"map literal":       `func handle(w http.ResponseWriter) { writeBody(w, 400, map[string]any{"error": map[string]string{"code": "x"}}) }`,
		"map assignment":    `func handle(w http.ResponseWriter) { m := map[string]any{}; m["error"] = "x"; writeBody(w, 400, m) }`,
		"tagged struct":     `type other struct { Fail string ` + "`json:\"error\"`" + ` }`,
		"untagged struct":   `type other struct { Error string }`,
		"alias":             `type mine = errorBody`,
	}
	fset := token.NewFileSet()
	base, err := parser.ParseFile(fset, "routes.go", clean, 0)
	if err != nil {
		t.Fatal(err)
	}
	if leaks, inside := envelopeLeaks(map[string]*ast.File{"routes.go": base}); len(leaks) != 0 || inside == 0 {
		t.Fatalf("the clean source is reported as leaking: %v inside=%d", leaks, inside)
	}
	for name, source := range cases {
		file, err := parser.ParseFile(fset, "workflow_mutant.go", "package server\n"+source, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if leaks, _ := envelopeLeaks(map[string]*ast.File{"routes.go": base, "workflow_mutant.go": file}); len(leaks) == 0 {
			t.Errorf("%s: an error body leaves the server outside writeError and the guard does not notice", name)
		}
	}
}

var bodyWriters = []string{"writeError", "writeProcessResponse"}

func responseBodyLeaks(files map[string]*ast.File) (reach []string, lowLevelCalls int) {
	for name, file := range files {
		for _, decl := range file.Decls {
			fn, isFunc := decl.(*ast.FuncDecl)
			if !isFunc {
				continue
			}
			typed := slices.Contains(bodyWriters, fn.Name.Name)
			ast.Inspect(fn, func(node ast.Node) bool {
				ident, ok := node.(*ast.Ident)
				if !ok {
					return true
				}
				if ident.Name == "writeBody" && fn.Name.Name != "writeBody" {
					if typed {
						lowLevelCalls++
					} else {
						reach = append(reach, name+" names writeBody in "+fn.Name.Name+", which is not one of the typed writers")
					}
				}
				if ident.Name == "writeProcessResponse" && name != "process.go" && fn.Name.Name != "writeProcessResponse" {
					reach = append(reach, name+" names the engine run response writer outside the process handler file")
				}
				return true
			})
		}
	}
	slices.Sort(reach)
	return reach, lowLevelCalls
}

func TestTheGenericBodyWriterIsReachedOnlyFromTheTypedWriters(t *testing.T) {
	t.Parallel()

	reach, calls := responseBodyLeaks(parsePackageSources(t, token.NewFileSet()))
	if len(reach) != 0 {
		t.Fatalf("the writer that takes any body is reachable beyond the typed writers: %v", reach)
	}
	if calls != len(bodyWriters) {
		t.Fatalf("scenario broken: writeBody is named %d times, once from each of %v", calls, bodyWriters)
	}
}

func TestTheResponseBodyGuardCatchesEveryWayAroundTheTypedWriters(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ file, source string }{
		"generic writer aliased in the process file": {"process.go", `func handle() { send := writeBody; send(nil, 200, 1) }`},
		"generic writer from another file":           {"other.go", `func handle(w http.ResponseWriter) { writeBody(w, 200, 1) }`},
		"engine response writer in another file":     {"other.go", `func handle() { writeProcessResponse(nil, 200, process.Response{}) }`},
	}
	fset := token.NewFileSet()
	parse := func(name, source string) *ast.File {
		file, err := parser.ParseFile(fset, name, "package server\n"+source, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return file
	}
	clean := map[string]*ast.File{
		"routes.go": parse("routes.go", `func writeError(w http.ResponseWriter) { writeBody(w, 400, errorEnvelope{}) }
func writeBody(w http.ResponseWriter, status int, body any) {}`),
		"process.go": parse("process.go", `func writeProcessResponse(w http.ResponseWriter) { writeBody(w, 200, 1) }
func handle(w http.ResponseWriter) { writeProcessResponse(w, 200, process.Response{}) }`),
	}
	if reach, calls := responseBodyLeaks(clean); len(reach) != 0 || calls != 2 {
		t.Fatalf("the typed writers are reported as leaks or not seen: %v calls=%d", reach, calls)
	}
	for name, mutant := range cases {
		files := map[string]*ast.File{mutant.file: parse(mutant.file, mutant.source)}
		for key, file := range clean {
			if key != mutant.file {
				files[key] = file
			}
		}
		if reach, _ := responseBodyLeaks(files); len(reach) == 0 {
			t.Errorf("%s: a body can reach the wire and the guard does not notice", name)
		}
	}
}

func TestOnlyTheRunHandlersHandFinishedRunsToTheRecorder(t *testing.T) {
	t.Parallel()

	var users []string
	for dir, prefix := range map[string]string{".": "", "workflowapi": "workflowapi/"} {
		for name, file := range parseDirSources(t, token.NewFileSet(), dir) {
			ast.Inspect(file, func(node ast.Node) bool {
				if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "Finished" {
					users = append(users, prefix+name)
				}
				return true
			})
		}
	}
	slices.Sort(users)
	if want := []string{"process.go", "workflowapi/runs.go"}; !slices.Equal(users, want) {
		t.Fatalf("run records are built in %v, want exactly %v: recording belongs to the two top-level run handlers, never to the engine, the task operator or the legacy route", users, want)
	}
}

func TestEachErrorCodeConstantCarriesItsWireValue(t *testing.T) {
	t.Parallel()

	cases := []struct {
		got  string
		want string
	}{
		{codeInvalidRequest, "invalid_request"},
		{codeSubjectNotFound, "subject_not_found"},
		{codeGraphUnavailable, "graph_unavailable"},
		{codeModelUnavailable, "model_unavailable"},
		{codeContextExceeded, "model_context_exceeded"},
		{codeRunDeadlineExceeded, "run_deadline_exceeded"},
		{codeConfigNotFound, "config_not_found"},
		{codeInvalidConfig, "invalid_config"},
	}

	for _, c := range cases {
		if c.got != c.want {
			t.Fatalf("an error code constant carries %q, want %q", c.got, c.want)
		}
	}
}

func TestRunsCeilsARunTheCallerNeverBoundedAtTenMinutes(t *testing.T) {
	t.Parallel()

	graph := &deadlineGraph{}

	rec := postRuns(t, newTestTurn(graph), `{"input":"hello","subject":42}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d — the ceiling must not cut an ordinary run, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !graph.nodeBounded {
		t.Fatal("the turn ran on a context carrying no deadline, and the request carried none of its own — the handler applies no ceiling at all")
	}

	const wantCeiling = 10 * time.Minute
	const observationSlack = 1 * time.Second
	if remaining := time.Until(graph.nodeDeadline); remaining <= wantCeiling-observationSlack || remaining > wantCeiling {
		t.Fatalf("the run's ceiling leaves %v, want %v less at most the %v this observation itself can cost", remaining, wantCeiling, observationSlack)
	}
}

func TestRunsCeilingStopsAtTheAnswerAndDoesNotReachTheWriteBack(t *testing.T) {
	t.Parallel()

	graph := &deadlineGraph{}

	rec := postRuns(t, newTestTurn(graph), `{"input":"hello","subject":42}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !graph.nodeBounded {
		t.Fatal("the run was never bounded, so this test cannot show what the bound excludes")
	}
	if graph.writeBounded {
		t.Fatal("the write-back inherited the run's ceiling; design §8.4 bounds everything up to and including the answer, and the filing comes after it")
	}
}

func TestRunsReturns200AndNamesTheDerivationCauseOnTheRecordWhenTheQuerySetFellBack(t *testing.T) {
	t.Parallel()

	const cause = "openaicompat: unexpected status 503: model is loading"

	model := &stubModel{deriveErr: errors.New(cause)}
	turn := loop.NewTurn(stubGraph{anchor: loop.Anchor{ID: 42, Substance: "anchor body"}, found: true}, model, nil, fixedSystem("system text"), "test-model", testLogger())

	rec := postRunsVerbose(t, turn, `{"input":"what is going on","subject":42}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: a degraded query set is not a failed run, and a non-2xx here would add an eighth code to the seven this route maintains; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got runRecordWire
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	if !strings.Contains(got.DerivationError, cause) {
		t.Fatalf("record.derivationError = %q under the literal JSON tag, want the endpoint's own sentence %q", got.DerivationError, cause)
	}
	if want := []string{"what is going on"}; !slices.Equal(got.Queries, want) {
		t.Fatalf("record.queries = %q, want %q", got.Queries, want)
	}
}

func TestRunsCarriesEveryDerivedQueryOntoTheWireAndLeavesTheCauseOffWhenThereIsNone(t *testing.T) {
	t.Parallel()

	model := &stubModel{derivedText: "a derived angle?\nanother derived angle?"}
	turn := loop.NewTurn(stubGraph{anchor: loop.Anchor{ID: 42, Substance: "anchor body"}, found: true}, model, nil, fixedSystem("system text"), "test-model", testLogger())

	rec := postRunsVerbose(t, turn, `{"input":"what is going on","subject":42}`)

	var got runRecordWire
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	if want := []string{"what is going on", "a derived angle?", "another derived angle?"}; !slices.Equal(got.Queries, want) {
		t.Fatalf("record.queries = %q, want %q: the reader of a record can only tell which questions the graph was asked if every one of them is on the wire", got.Queries, want)
	}
	if got.DerivationError != "" {
		t.Fatalf("record.derivationError = %q on a run that derived; an empty string is what a dropped field decodes to, so this is the assertion that discriminates", got.DerivationError)
	}
}

func TestRunsNamesAnInputThatWasNotSentAsAQueryOnTheWireAndLeavesTheKeyOffWhenItWas(t *testing.T) {
	t.Parallel()

	turn := loop.NewTurn(stubGraph{anchor: loop.Anchor{ID: 42, Substance: "anchor body"}, found: true}, &stubModel{deriveErr: errors.New("down")}, nil, fixedSystem("system text"), "test-model", testLogger())

	long := postRunsVerbose(t, turn, `{"input":"`+strings.Repeat("x", 300)+`","subject":42}`)
	if long.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: a long input is content and never fails the run; body=%s", long.Code, http.StatusOK, long.Body.String())
	}
	var got runRecordWire
	if err := json.Unmarshal(long.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, long.Body.String())
	}
	if !strings.Contains(got.InputNotPhrase, "300 bytes") {
		t.Fatalf("record.inputNotPhrase = %q under the literal JSON tag, want it to name the input's 300 bytes", got.InputNotPhrase)
	}

	short := postRunsVerbose(t, turn, `{"input":"what is going on","subject":42}`)
	if short.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: a phrase run that failed has no record to leave the key off; body=%s", short.Code, http.StatusOK, short.Body.String())
	}
	if !strings.Contains(short.Body.String(), `"query":"what is going on"`) {
		t.Fatalf("the phrase run did not carry its query; body=%s", short.Body.String())
	}
	if strings.Contains(short.Body.String(), "inputNotPhrase") {
		t.Fatalf("the record of a phrase input carries the key inputNotPhrase; it must be absent, not empty; body=%s", short.Body.String())
	}
}

func TestARunWithTooLittleTimeLeftForAJudgementCallIsNotFiledAsAModelFailure(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	graph := stubGraph{anchor: loop.Anchor{ID: 42, Type: "documentation", Name: "Subject", Substance: "anchor body"}, found: true}
	rec := postRunsWithContext(t, ctx, newTestTurn(graph), `{"input":"hello","subject":42}`)

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want %d — the run ran out of affordable time, which is the service's own clock rather than an upstream failure; body=%s", rec.Code, http.StatusGatewayTimeout, rec.Body.String())
	}
	assertErrorCode(t, rec, codeRunDeadlineExceeded)

	message := errorMessage(t, rec)
	if strings.Contains(message, "the model call did not complete") {
		t.Fatalf("error.message = %q blames a model call that was never made", message)
	}
	if !strings.Contains(message, "so none was made") {
		t.Fatalf("error.message = %q does not say that no judgement call was attempted", message)
	}
	if !strings.Contains(message, "80000 prompt bytes") {
		t.Fatalf("error.message = %q drops the arithmetic the guard computed, leaving the reader with a bound and no way to recompute it", message)
	}
}

var workflowPrefix = regexp.MustCompile(`(^|\s)/workflow`)

func workflowMentions(files map[string]*ast.File) []string {
	var found []string
	for name, file := range files {
		for _, spec := range file.Imports {
			if path, _ := strconv.Unquote(spec.Path.Value); strings.Contains(path, "workflowapi") {
				found = append(found, name+" imports "+path)
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok && len(call.Args) > 0 {
				if method, ok := call.Fun.(*ast.SelectorExpr); ok && (method.Sel.Name == "Handle" || method.Sel.Name == "HandleFunc") {
					if _, readable := stringValueOf(call.Args[0]); !readable {
						found = append(found, fmt.Sprintf("%s registers a pattern the guard cannot read", name))
					}
				}
			}
			if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				if value, err := strconv.Unquote(literal.Value); err == nil && workflowPrefix.MatchString(value) {
					found = append(found, fmt.Sprintf("%s has the literal %q", name, value))
				}
			}
			return true
		})
	}
	slices.Sort(found)
	return found
}

func requestURIReads(files map[string]*ast.File) []string {
	var found []string
	for name, file := range files {
		var stack []ast.Node
		ast.Inspect(file, func(node ast.Node) bool {
			if node == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, node)
			selector, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch selector.Sel.Name {
			case "RequestURI":
				found = append(found, name+" reads RequestURI")
			case "URL":
				queried := false
				if len(stack) >= 3 {
					outer, isSelector := stack[len(stack)-2].(*ast.SelectorExpr)
					call, isCall := stack[len(stack)-3].(*ast.CallExpr)
					queried = isSelector && isCall && outer.X == selector && outer.Sel.Name == "Query" && call.Fun == outer
				}
				if !queried {
					found = append(found, name+" reads the request URL other than through Query")
				}
			}
			return true
		})
	}
	slices.Sort(found)
	return found
}

func TestTheServerDecidesNothingFromTheRequestPathOutsideItsPatterns(t *testing.T) {
	t.Parallel()

	files := parsePackageSources(t, token.NewFileSet())
	queries := 0
	ast.Inspect(files["routes.go"], func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "Query" {
			queries++
		}
		return true
	})
	if queries == 0 {
		t.Fatal("scenario broken: the verbose query is no longer read in routes.go")
	}
	if got := requestURIReads(files); len(got) != 0 {
		t.Fatalf("the server reads the request path, a second routing view: %v", got)
	}
	for name, source := range map[string]string{
		"decoded path against a split literal": `func f(r *http.Request) bool { return r.URL.Path == "/work"+"flow/teapot" }`,
		"raw path":                             `func f(r *http.Request) string { return r.URL.RawPath }`,
		"escaped path":                         `func f(r *http.Request) string { return r.URL.EscapedPath() }`,
		"url string":                           `func f(r *http.Request) string { return r.URL.String() }`,
		"request uri":                          `func f(r *http.Request) string { return r.RequestURI }`,
		"url bound to a name":                  `func f(r *http.Request) { u := r.URL; _ = u.Path }`,
		"url passed on":                        `func f(r *http.Request) { g(r.URL) }`,
		"query result discarded of a copy":     `func f(r *http.Request) { _ = r.URL.Query }`,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "mutant.go", "package server\n"+source, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(requestURIReads(map[string]*ast.File{"mutant.go": file})) == 0 {
			t.Errorf("%s: not noticed", name)
		}
	}
	clean, err := parser.ParseFile(token.NewFileSet(), "clean.go", "package server\nfunc f(r *http.Request) { _ = r.URL.Query()[0] }", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := requestURIReads(map[string]*ast.File{"clean.go": clean}); len(got) != 0 {
		t.Fatalf("a query read is reported: %v", got)
	}
}

func TestTheServerNeitherImportsNorMentionsTheWorkflowAPI(t *testing.T) {
	t.Parallel()

	files := parsePackageSources(t, token.NewFileSet())
	if _, ok := files["routes.go"]; !ok {
		t.Fatal("scenario broken: routes.go was not read")
	}
	if got := workflowMentions(files); len(got) != 0 {
		t.Fatalf("the server reaches the workflow API or its prefix: %v", got)
	}
	for name, source := range map[string]string{
		"a mount":                     `func f(mux *http.ServeMux) { mux.Handle("/workflow/", nil) }`,
		"a method pattern":            `func f(mux *http.ServeMux) { mux.HandleFunc("GET /workflow/teapot", nil) }`,
		"a pattern built at run time": `func f(mux *http.ServeMux) { mux.Handle(strings.Join([]string{"", "workflow", ""}, "/"), nil) }`,
		"an interception":             `func f(r *http.Request) bool { return r.URL.Path == "/workflow/teapot" }`,
		"an import of the package":    "import _ \"github.com/telmengedar/processor/internal/server/workflowapi\"",
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "mutant.go", "package server\n"+source, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(workflowMentions(map[string]*ast.File{"mutant.go": file})) == 0 {
			t.Errorf("%s: not noticed", name)
		}
	}
}
