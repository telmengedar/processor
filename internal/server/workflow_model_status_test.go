package server

import (
	"context"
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

func TestStartRun_ModelAnswersForbidden_AnswersAndRecordsTheStatus(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	body := `{"processId":` + strconv.FormatInt(retriedJudgement(t, g), 10) + `,"arguments":{"task":"task"}}`
	store := &runStore{}
	runs := workflow.NewRuns(store, 77, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	profile, err := openaiprofile.Parse(`{"version":1}`)
	if err != nil {
		t.Fatal(err)
	}
	transport := modelTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":{"message":"SERVER-TEXT-MARKER"}}`))}, nil
	})
	client, err := openaicompat.NewClient("https://contained.invalid", "model", "", loop.Sampling{}, &http.Client{Transport: transport}).WithProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	h := composed(g, workflowToken, runs, &loop.Turn{}, &process.Engine{Graph: g, Model: client})

	got := post(h, "/workflow/runs", "Bearer "+workflowToken, body)
	runs.Close(context.Background())

	const want = "step completion failed: model server answered status 403"
	if got.Code != http.StatusBadGateway || !strings.Contains(got.Body.String(), want) {
		t.Fatalf("answer = %d %s", got.Code, got.Body.String())
	}
	completed := store.completions()
	if len(completed) != 1 {
		t.Fatalf("scenario broken: %d completed records", len(completed))
	}
	record := string(completed[0].run.Content)
	if !strings.Contains(record, want) {
		t.Fatalf("record = %s", record)
	}
	for _, text := range []string{got.Body.String(), record} {
		if strings.Contains(text, "SERVER-TEXT-MARKER") || strings.Contains(text, "contained.invalid") {
			t.Errorf("server text or address in %s", text)
		}
	}
}
