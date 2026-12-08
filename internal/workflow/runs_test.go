package workflow_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type captureStore struct {
	mu     sync.Mutex
	writes []workflow.RunWrite
}

func (s *captureStore) WriteProcessRun(_ context.Context, run workflow.RunWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes = append(s.writes, run)
	return nil
}

func (s *captureStore) ListProcessRuns(context.Context, workflow.RunQuery) (workflow.RunPage, error) {
	return workflow.RunPage{}, nil
}

func recordedWith(t *testing.T, text string) workflow.RunRecord {
	t.Helper()
	store := &captureStore{}
	runs := workflow.NewRuns(store, 1, nil)
	runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Request: process.Request{Arguments: map[string]any{"k": text}}, Response: process.Response{Status: "completed", Output: map[string]any{"k": text}}})
	runs.Close(context.Background())
	if len(store.writes) != 1 {
		t.Fatalf("scenario broken: %d records written", len(store.writes))
	}
	var record workflow.RunRecord
	if err := json.Unmarshal(store.writes[0].Content, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestAValueSerialisingToExactlyTheBoundIsStoredWholeAndOneByteMoreIsTruncated(t *testing.T) {
	t.Parallel()
	const envelope = len(`{"k":""}`)
	exact := recordedWith(t, strings.Repeat("a", workflow.RunBoundBytes-envelope))
	if exact.ArgumentsTruncated || exact.OutputTruncated {
		t.Fatal("a value of exactly the bound was flagged as truncated")
	}
	if args, ok := exact.Arguments.(map[string]any); !ok || len(args["k"].(string)) != workflow.RunBoundBytes-envelope {
		t.Fatalf("a value of exactly the bound was not stored whole: %T", exact.Arguments)
	}
	over := recordedWith(t, strings.Repeat("a", workflow.RunBoundBytes-envelope+1))
	text, isText := over.Arguments.(string)
	if !over.ArgumentsTruncated || !over.OutputTruncated || !isText || len(text) != workflow.RunBoundBytes {
		t.Fatalf("one byte over the bound: truncated=%v/%v stored=%T len=%d", over.ArgumentsTruncated, over.OutputTruncated, over.Arguments, len(text))
	}
}
