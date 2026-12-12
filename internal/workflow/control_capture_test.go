package workflow_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func TestRunsRecordRetainsOpaqueControlJoinAfterRunIDAssignment(t *testing.T) {
	t.Parallel()
	const captureID = "ab17f2bd0a2be882b50274942f5c309e"
	response := process.Response{Status: "completed", Trace: []process.Trace{{StepID: 153066, ControlCaptureID: captureID}, {StepID: 153071, ControlCaptureID: captureID}, {StepID: 153073}}}
	runID := workflow.NewRunID()
	store := &captureStore{}
	runs := workflow.NewRuns(store, 1, nil)
	runs.Record(workflow.Finished{RunID: runID, Via: workflow.ViaWorkflow, Response: response})
	runs.Close(context.Background())
	if len(store.writes) != 1 {
		t.Fatal("archive scenario was not recorded")
	}
	var record workflow.RunRecord
	if err := json.Unmarshal(store.writes[0].Content, &record); err != nil {
		t.Fatal(err)
	}
	if record.RunID != runID || len(record.Trace) != 3 || record.Trace[0].ControlCaptureID != captureID || record.Trace[1].ControlCaptureID != captureID || record.Trace[2].ControlCaptureID != "" {
		t.Fatal("opaque capture join lost in archive")
	}
	if strings.Count(string(store.writes[0].Content), `"controlCaptureId"`) != 2 {
		t.Fatal("unrelated trace gained diagnostic field")
	}
}
