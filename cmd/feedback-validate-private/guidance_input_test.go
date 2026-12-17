package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestGuidanceV2Admission(t *testing.T) {
	histogram := map[string]any{}
	for i := 1; i <= 9; i++ {
		histogram["row"+string(rune('0'+i))] = 0
	}
	guidance := map[string]any{"found": false, "skippedRows": []int{}, "skippedCount": 0, "skippedContractFailureByRow": histogram}
	valid := map[string]any{"version": 2, "question": map[string]any{"customerId": 11}, "guidance": guidance}
	raw, _ := json.Marshal(valid)
	var decoded privateInput
	if json.Unmarshal(raw, &decoded) != nil || !phaseInput("guidance", decoded) || !exactPhaseKeys(raw, "guidance") {
		t.Fatal("valid v2 rejected")
	}
	for _, change := range []string{"version1", "rawreply", "nulloptional", "missingrows", "duplicate", "swappedhist", "sentinel"} {
		t.Run(change, func(t *testing.T) {
			var copy map[string]any
			json.Unmarshal(raw, &copy)
			g := copy["guidance"].(map[string]any)
			switch change {
			case "version1":
				copy["version"] = 1
			case "rawreply":
				copy["version"] = 1
				delete(copy, "guidance")
				copy["reply"] = map[string]any{"found": false, "skipped": []int{}}
			case "nulloptional":
				g["scopeRow"] = nil
			case "missingrows":
				delete(g, "skippedRows")
			case "duplicate":
				g["skippedRows"] = []int{1, 1}
				g["skippedCount"] = 2
			case "swappedhist":
				g["skippedCount"] = 1
			case "sentinel":
				g["text"] = "PRIVATE"
			}
			bad, _ := json.Marshal(copy)
			args := testArgs(t)
			for i := range args {
				if args[i] == "before-customer" {
					args[i] = "guidance"
				}
			}
			args = append(args, "--job-ordinal", "1")
			var out bytes.Buffer
			dialed := false
			code := command(args, bytes.NewReader(bad), &out, func() error { return nil }, func() (readClient, error) { dialed = true; return &fakeReadClient{}, nil })
			if code != 1 || dialed || strings.Contains(out.String(), "PRIVATE") {
				t.Fatal("invalid v2 admitted")
			}
		})
	}
}
