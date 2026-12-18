package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

type guidanceInput struct {
	Found        *bool           `json:"found"`
	SkippedCount *int            `json:"skippedCount"`
	SkippedRows  []int           `json:"skippedRows"`
	ByRow        map[string]*int `json:"skippedContractFailureByRow"`
	ScopeRow     *int            `json:"scopeRow,omitempty"`
	InsightID    *int64          `json:"insightId,omitempty"`
}

func (g guidanceInput) valid() bool {
	if g.Found == nil || g.SkippedCount == nil || g.SkippedRows == nil || len(g.SkippedRows) > 9 || *g.SkippedCount != len(g.SkippedRows) || len(g.ByRow) != 9 {
		return false
	}
	counts := [9]int{}
	for _, row := range g.SkippedRows {
		if row < 1 || row > 9 || counts[row-1] != 0 {
			return false
		}
		counts[row-1]++
	}
	for i, count := range counts {
		n := g.ByRow[fmt.Sprintf("row%d", i+1)]
		if n == nil || *n != count {
			return false
		}
	}
	if !*g.Found {
		return g.ScopeRow == nil && g.InsightID == nil
	}
	return g.ScopeRow != nil && *g.ScopeRow >= 1 && *g.ScopeRow <= 9 && counts[*g.ScopeRow-1] == 0 && g.InsightID != nil && *g.InsightID > 0 && *g.InsightID <= 9007199254740991
}

func (g *guidanceInput) UnmarshalJSON(raw []byte) error {
	type plain guidanceInput
	var v plain
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || v.Found == nil {
		return errors.New("invalid_guidance")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return errors.New("invalid_guidance")
	}
	required := []string{"found", "skippedRows", "skippedCount", "skippedContractFailureByRow"}
	if *v.Found {
		required = append(required, "scopeRow", "insightId")
	}
	if len(fields) != len(required) {
		return errors.New("invalid_guidance")
	}
	for _, key := range required {
		if len(fields[key]) == 0 || string(fields[key]) == "null" {
			return errors.New("invalid_guidance")
		}
	}
	*g = guidanceInput(v)
	if !g.valid() {
		return errors.New("invalid_guidance")
	}
	return nil
}
