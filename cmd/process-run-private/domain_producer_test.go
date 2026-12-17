package main

import (
	"encoding/json"
	"testing"
)

const frozenIngestResponse = `{"mode":"result","value":{"status":"partial","llmCalls":3,"feedback":[{"outcome":"facts:5"},{"outcome":"contract-failure"},{"outcome":"repair"}],"unmappedStates":0,"measurements":{"version":1,"complete":true,"classes":{"newFeedback":{"eligible":1,"facts":1,"notGeneralisable":0,"contractFailure":0,"inputTooLarge":0},"existingFeedback":{"eligible":1,"facts":0,"notGeneralisable":0,"contractFailure":1,"inputTooLarge":0}},"units":{"rating":{"class":"newFeedback","outcome":"facts"},"atsComment":{"class":"existingFeedback","outcome":"contractFailure"}}},"appliedToEnd":true,"graphStatus":"COMPLETED","nodesCreated":0,"nodesUpdated":0,"nodesUnchanged":0,"edgesAdded":0,"edgesRemoved":0}}`
const frozenConsolidationResponse = `{"mode":"result","value":{"measurements":{"version":2,"complete":true,"chunkBytes":20480,"packedStages":"CQBVAGQAyAAyAAQAAgABAAEAAAAACQEKAGUAyQAAAAQAAAAAAAAAAAAA"},"status":"unknown","plannedJudgements":0,"plannedApplies":0,"plannedVisits":0,"llmCalls":3,"scopes":[{"key":"SYNTHETIC_SCOPE","row":9,"outcome":"contract-failure","chunks":1,"merges":1,"created":false,"failedStageKind":"merge","failedStageOrdinal":2}],"rejectedRule1":0,"rejectedRule2":0,"fallbackLabels":0,"extractsCreated":0,"extractsUpdated":1,"extractsUnchanged":0,"extractsDeleted":0}}`

func TestDomainFrozenProducerResponses(t *testing.T) {
	for _, tc := range []struct{ profile, raw string }{{"ingest-v2", frozenIngestResponse}, {"consolidation-v2", frozenConsolidationResponse}} {
		var response struct {
			Mode  string         `json:"mode"`
			Value map[string]any `json:"value"`
		}
		if err := json.Unmarshal([]byte(tc.raw), &response); err != nil || response.Mode != "result" {
			t.Fatal("producer envelope")
		}
		d, available, hold := projectDomain(tc.profile, map[string]any{"receipt": response.Value})
		if available != (tc.profile == "ingest-v2") || d.Measurements == nil || !d.Measurements.Complete {
			t.Fatal("producer measurement rejected")
		}
		if tc.profile == "ingest-v2" {
			if d.Measurements.Classes.NewFeedback.Facts != 1 || d.Measurements.Classes.ExistingFeedback.ContractFailure != 1 || d.Measurements.Units.Override != nil {
				t.Fatal("producer class/slot mapping")
			}
		} else {
			if !hold || *d.Measurements.StageCount != 2 || len(*d.FailedStages) != 1 || (*d.FailedStages)[0] != [4]uint64{1, 9, 2, 2} {
				t.Fatal("producer stage/HOLD mapping")
			}
			rows, ok := decodeDomainStages(*d.Measurements.PackedStages)
			if !ok || rows[0].Values[4] != 2 || rows[0].Kind != 1 || rows[1].Kind != 2 || rows[1].Available {
				t.Fatal("producer outcomes/unavailable")
			}
		}
	}
}
