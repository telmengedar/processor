package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/openaiprofile"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type modelTransport func(*http.Request) (*http.Response, error)

func (f modelTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func retriedJudgement(t *testing.T, g *workflowGraph) int64 {
	t.Helper()
	temperature := 0.3
	b := process.Blueprint{Version: 2, Name: "Judge", Entry: "judge", MaxJudgements: 2, Inputs: map[string]process.Declaration{"task": {Type: "string"}}, Outputs: map[string]process.Declaration{"answer": {Type: "string"}}, Nodes: []process.DraftNode{
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: process.Step{Version: 2, Key: "judge", Kind: "judgement", NoAnswerRetry: &process.RetryPolicy{Attempts: 1, Temperature: &temperature}}},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Answer"},
		{Symbol: "end", Type: "process-step", Name: "end", Body: process.Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"answer": "done"}}},
	}, Edges: []process.DraftEdge{{From: "prompt", To: "judge", Role: "prompt"}, {From: "judge", To: "end", Default: true}}}
	p, err := process.Import(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	return p.ProcessID
}

func correlatedHandler(t *testing.T, g *workflowGraph, runs *workflow.Runs, profile string, sent *[]map[string]string) http.Handler {
	t.Helper()
	parsed, err := openaiprofile.Parse(profile)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	transport := modelTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		*sent = append(*sent, body.Metadata)
		calls++
		content := ""
		if calls%2 == 0 {
			content = "answer"
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"finish_reason":"stop","message":{"content":"` + content + `"}}]}`))}, nil
	})
	client, err := openaicompat.NewClient("https://contained.invalid", "model", "", loop.Sampling{}, &http.Client{Transport: transport}).WithProfile(parsed)
	if err != nil {
		t.Fatal(err)
	}
	return composed(g, workflowToken, runs, &loop.Turn{}, &process.Engine{Graph: g, Model: client})
}

func startedRunID(t *testing.T, h http.Handler, body string) string {
	t.Helper()
	got := post(h, "/workflow/runs", "Bearer "+workflowToken, body)
	var started struct {
		RunID string `json:"runId"`
	}
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &started) != nil || !workflow.ValidRunID(started.RunID) {
		t.Fatalf("run not started: %d %s", got.Code, got.Body.String())
	}
	return started.RunID
}

func TestStartRun_ProfileWithCorrelationKey_SendsTheRunIDOnEveryModelRequest(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	body := `{"processId":` + strconv.FormatInt(retriedJudgement(t, g), 10) + `,"arguments":{"task":"task"}}`
	runs := workflow.NewRuns(&runStore{}, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	var sent []map[string]string
	h := correlatedHandler(t, g, runs, `{"version":1,"correlationKey":"correlation"}`, &sent)

	first, second := startedRunID(t, h, body), startedRunID(t, h, body)

	if len(sent) != 4 || first == second {
		t.Fatalf("scenario broken: %d requests, runs %s %s", len(sent), first, second)
	}
	for i, want := range []string{first, first, second, second} {
		if got := sent[i]["correlation"]; got != want {
			t.Errorf("request %d carries %q, want run id %q", i, got, want)
		}
	}
}

func TestStartRun_ProfileWithoutCorrelationKey_SendsOnlyTheStaticMetadata(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	body := `{"processId":` + strconv.FormatInt(retriedJudgement(t, g), 10) + `,"arguments":{"task":"task"}}`
	runs := workflow.NewRuns(&runStore{}, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	var sent []map[string]string
	h := correlatedHandler(t, g, runs, `{"version":1,"metadata":{"prompt":"p"}}`, &sent)

	startedRunID(t, h, body)

	if len(sent) != 2 {
		t.Fatalf("scenario broken: %d requests", len(sent))
	}
	for i, metadata := range sent {
		if len(metadata) != 1 || metadata["prompt"] != "p" {
			t.Errorf("request %d metadata = %v", i, metadata)
		}
	}
}
