package process

import (
	"encoding/json"
	"math"
	"math/big"
	"reflect"

	"github.com/telmengedar/processor/internal/loop"
)

func recallBudget(args map[string]any) (int, error) {
	for key := range args {
		if key != "query" && key != "filter" && key != "maxBytes" {
			return 0, failure("tool_input", "unsupported bounded recall argument")
		}
	}
	n, ok := number(args["maxBytes"])
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < 256 {
		return 0, failure("tool_input", "maxBytes must be an integer of at least 256")
	}
	if raw, ok := args["maxBytes"].(json.Number); ok {
		exact, valid := new(big.Rat).SetString(raw.String())
		if !valid || !exact.IsInt() {
			return 0, failure("tool_input", "maxBytes must be an integer of at least 256")
		}
	}
	if n >= math.MaxInt {
		return math.MaxInt, nil
	}
	return int(n), nil
}

func boundedRecall(candidates []loop.Candidate, maxBytes int) (map[string]any, error) {
	admitted := make([]loop.Candidate, 0, len(candidates))
	admission := map[string]any{"returned": len(candidates), "admitted": 0, "excludedForBytes": len(candidates), "maxBytes": maxBytes}
	result := map[string]any{"ok": true, "value": admitted, "admission": admission}
	for _, candidate := range candidates {
		next := append(admitted, candidate)
		admission["admitted"] = len(next)
		admission["excludedForBytes"] = len(candidates) - len(next)
		result["value"] = next
		encoded, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= maxBytes {
			admitted = next
		}
	}
	admission["admitted"] = len(admitted)
	admission["excludedForBytes"] = len(candidates) - len(admitted)
	result["value"] = admitted
	return result, nil
}

func excludedRows(candidates, admitted []loop.Candidate) []Withheld {
	var excluded []Withheld
	for _, candidate := range candidates {
		if len(admitted) > 0 && reflect.DeepEqual(candidate, admitted[0]) {
			admitted = admitted[1:]
			continue
		}
		encoded, _ := json.Marshal(candidate)
		excluded = append(excluded, Withheld{ID: candidate.ID, Part: "row", Bytes: len(encoded)})
	}
	return excluded
}
