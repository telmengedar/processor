package main

import (
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
)

const domainMaxInteger = uint64(9007199254740991)

type domainOutcomes struct {
	Unchanged        uint64 `json:"unchanged"`
	Repair           uint64 `json:"repair"`
	NoText           uint64 `json:"noText"`
	NotGeneralisable uint64 `json:"notGeneralisable"`
	ContractFailure  uint64 `json:"contractFailure"`
	InputTooLarge    uint64 `json:"inputTooLarge"`
	Removed          uint64 `json:"removed"`
	Facts            uint64 `json:"facts"`
}

type domainScopeOutcomes struct {
	Unchanged       uint64 `json:"unchanged"`
	Updated         uint64 `json:"updated"`
	ContractFailure uint64 `json:"contractFailure"`
	Deleted         uint64 `json:"deleted"`
	Relabelled      uint64 `json:"relabelled"`
}

type domainGuidance struct {
	Found                       bool              `json:"found"`
	ScopeRow                    *uint64           `json:"scopeRow,omitempty"`
	InsightID                   *uint64           `json:"insightId,omitempty"`
	SkippedCount                uint64            `json:"skippedCount"`
	SkippedContractFailureByRow map[string]uint64 `json:"skippedContractFailureByRow"`
}

type domainResult struct {
	SchemaVersion            int                            `json:"schemaVersion"`
	Profile                  string                         `json:"profile"`
	State                    string                         `json:"state"`
	P7MeasurementsComplete   bool                           `json:"p7MeasurementsComplete"`
	ReceiptStatus            string                         `json:"receiptStatus,omitempty"`
	ReportedLlmCalls         *uint64                        `json:"reportedLlmCalls,omitempty"`
	GraphStatus              string                         `json:"graphStatus,omitempty"`
	AppliedToEnd             *bool                          `json:"appliedToEnd,omitempty"`
	CustomerFound            *bool                          `json:"customerFound,omitempty"`
	Counters                 *domainCounters                `json:"counters,omitempty"`
	FeedbackItemCount        *uint64                        `json:"feedbackItemCount,omitempty"`
	FeedbackOutcomes         *domainOutcomes                `json:"feedbackOutcomes,omitempty"`
	AcceptedFactCount        *uint64                        `json:"acceptedFactCount,omitempty"`
	TextStorageReportedCount *uint64                        `json:"textStorageReportedCount,omitempty"`
	TextNotStoredCount       *uint64                        `json:"textNotStoredCount,omitempty"`
	ScopeCount               *uint64                        `json:"scopeCount,omitempty"`
	ScopeOutcomes            *domainScopeOutcomes           `json:"scopeOutcomes,omitempty"`
	ScopesByRow              map[string]domainScopeOutcomes `json:"scopesByRow,omitempty"`
	ReportedChunks           *uint64                        `json:"reportedChunks,omitempty"`
	ReportedMerges           *uint64                        `json:"reportedMerges,omitempty"`
	Guidance                 *domainGuidance                `json:"guidance,omitempty"`
}

func domainInteger(v any) (uint64, bool) {
	switch n := v.(type) {
	case json.Number:
		if len(n) > 64 {
			return 0, false
		}
		if _, err := strconv.ParseFloat(string(n), 64); err != nil {
			return 0, false
		}
		if i := strings.IndexAny(string(n), "eE"); i >= 0 {
			e, err := strconv.Atoi(string(n)[i+1:])
			if err != nil || e < -64 || e > 64 {
				return 0, false
			}
		}
		r, ok := new(big.Rat).SetString(string(n))
		if !ok || !r.IsInt() || r.Sign() < 0 || !r.Num().IsUint64() {
			return 0, false
		}
		v := r.Num().Uint64()
		return v, v <= domainMaxInteger
	case float32:
		return domainInteger(float64(n))
	case int8:
		return domainInteger(int64(n))
	case int16:
		return domainInteger(int64(n))
	case uint8:
		return domainInteger(uint64(n))
	case uint16:
		return domainInteger(uint64(n))
	case float64:
		return uint64(n), !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 && n <= float64(domainMaxInteger) && math.Trunc(n) == n
	case int:
		return domainInteger(int64(n))
	case int64:
		if n < 0 {
			return 0, false
		}
		return domainInteger(uint64(n))
	case uint64:
		return n, n <= domainMaxInteger
	case uint:
		return domainInteger(uint64(n))
	case int32:
		return domainInteger(int64(n))
	case uint32:
		return domainInteger(uint64(n))
	default:
		return 0, false
	}
}
func domainNumber(m map[string]any, k string) (*uint64, bool) {
	v, ok := domainInteger(m[k])
	return &v, ok
}
func domainEnum(v any, allowed ...string) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	for _, a := range allowed {
		if s == a {
			return s, true
		}
	}
	return "", false
}
func domainAdd(dst *uint64, n uint64) bool {
	if n > domainMaxInteger-*dst {
		return false
	}
	*dst += n
	return true
}
func domainArray(v any) ([]any, bool) { a, ok := v.([]any); return a, ok && len(a) <= 4096 }
func domainRow(v any) (string, bool) {
	n, ok := domainInteger(v)
	if !ok || n < 1 || n > 9 {
		return "", false
	}
	return []string{"", "row1", "row2", "row3", "row4", "row5", "row6", "row7", "row8", "row9"}[n], true
}
func domainRows() map[string]domainScopeOutcomes {
	return map[string]domainScopeOutcomes{"row1": {}, "row2": {}, "row3": {}, "row4": {}, "row5": {}, "row6": {}, "row7": {}, "row8": {}, "row9": {}}
}

func projectDomain(profile string, output map[string]any) (result *domainResult, available bool, hold bool) {
	d := &domainResult{SchemaVersion: 1, Profile: profile, State: "unsupported"}
	defer func() {
		if result == nil {
			return
		}
		body, err := json.Marshal(result)
		if err != nil || len(body) > 16<<10 {
			result = &domainResult{SchemaVersion: 1, Profile: profile, State: "unsupported"}
			available = false
		}
	}()
	if _, ok := domainEnum(profile, "setup-v1", "ingest-v1", "consolidation-v1", "guidance-v1"); !ok {
		return nil, false, false
	}
	if profile == "guidance-v1" {
		return projectGuidance(d, output)
	}
	r, ok := output["receipt"].(map[string]any)
	if !ok {
		d.State = "unavailable"
		return d, false, false
	}
	if s, _ := r["status"].(string); s == "unknown" || s == "UNKNOWN" {
		hold = true
	}
	if s, _ := r["graphStatus"].(string); s == "UNKNOWN" {
		hold = true
	}
	invalid := func() (*domainResult, bool, bool) {
		return &domainResult{SchemaVersion: 1, Profile: profile, State: "unsupported"}, false, hold
	}
	if profile == "setup-v1" {
		if d.GraphStatus, ok = domainEnum(r["status"], "COMPLETED", "FAILED", "UNKNOWN"); !ok {
			return invalid()
		}
		c := &domainCounters{}
		for k, dst := range map[string]**uint64{"nodesCreated": &c.NodesCreated, "nodesUpdated": &c.NodesUpdated, "nodesUnchanged": &c.NodesUnchanged, "edgesAdded": &c.EdgesAdded, "edgesUpdated": &c.EdgesUpdated, "edgesRemoved": &c.EdgesRemoved} {
			if *dst, ok = domainNumber(r, k); !ok {
				return invalid()
			}
		}
		d.Counters = c
		d.State = "complete"
		return d, true, hold
	}
	if d.ReceiptStatus, ok = domainEnum(r["status"], "completed", "partial", "stale", "rejected", "failed", "unknown"); !ok {
		return invalid()
	}
	if d.ReportedLlmCalls, ok = domainNumber(r, "llmCalls"); !ok {
		return invalid()
	}
	if profile == "ingest-v1" {
		if v, present := r["appliedToEnd"]; present {
			b, valid := v.(bool)
			if !valid {
				return invalid()
			}
			d.AppliedToEnd = &b
		}
		if d.ReceiptStatus == "stale" || d.ReceiptStatus == "rejected" || d.ReceiptStatus == "failed" {
			d.State = "partial"
			return d, false, hold
		}
		if d.AppliedToEnd == nil {
			return invalid()
		}
		if d.GraphStatus, ok = domainEnum(r["graphStatus"], "COMPLETED", "FAILED", "UNKNOWN"); !ok {
			return invalid()
		}
		c := &domainCounters{}
		for k, dst := range map[string]**uint64{"unmappedStates": &c.UnmappedStates, "nodesCreated": &c.NodesCreated, "nodesUpdated": &c.NodesUpdated, "nodesUnchanged": &c.NodesUnchanged, "edgesAdded": &c.EdgesAdded, "edgesRemoved": &c.EdgesRemoved} {
			if *dst, ok = domainNumber(r, k); !ok {
				return invalid()
			}
		}
		a, valid := domainArray(r["feedback"])
		if !valid {
			return invalid()
		}
		out := &domainOutcomes{}
		var facts, stored, notstored uint64
		for _, v := range a {
			m, valid := v.(map[string]any)
			if !valid {
				return invalid()
			}
			s, valid := domainEnum(m["outcome"], "unchanged", "repair", "no-text", "not-generalisable", "contract-failure", "input-too-large", "removed", "facts:0", "facts:1", "facts:2", "facts:3", "facts:4", "facts:5")
			if !valid {
				return invalid()
			}
			switch s {
			case "unchanged":
				out.Unchanged++
			case "repair":
				out.Repair++
			case "no-text":
				out.NoText++
			case "not-generalisable":
				out.NotGeneralisable++
			case "contract-failure":
				out.ContractFailure++
			case "input-too-large":
				out.InputTooLarge++
			case "removed":
				out.Removed++
			default:
				out.Facts++
				facts += uint64(s[6] - '0')
			}
			if v, present := m["textStored"]; present {
				s, valid := domainEnum(v, "yes", "no")
				if !valid {
					return invalid()
				}
				stored++
				if s == "no" {
					notstored++
				}
			}
		}
		count := uint64(len(a))
		d.Counters = c
		d.FeedbackItemCount = &count
		d.FeedbackOutcomes = out
		d.AcceptedFactCount = &facts
		d.TextStorageReportedCount = &stored
		d.TextNotStoredCount = &notstored
		d.State = "complete"
		return d, true, hold
	}
	return projectConsolidation(d, r, hold)
}

func projectConsolidation(d *domainResult, r map[string]any, hold bool) (*domainResult, bool, bool) {
	invalid := func() (*domainResult, bool, bool) {
		return &domainResult{SchemaVersion: 1, Profile: d.Profile, State: "unsupported"}, false, hold
	}
	if v, present := r["customer"]; present {
		if v != "not-found" || d.ReceiptStatus != "completed" || *d.ReportedLlmCalls != 0 {
			return invalid()
		}
		b := false
		d.CustomerFound = &b
		d.State = "partial"
		return d, false, hold
	}
	if v, present := r["reason"]; present && v == "capacity" && d.ReceiptStatus == "failed" {
		d.State = "partial"
		return d, false, hold
	}
	c := &domainCounters{}
	normal := d.ReceiptStatus != "unknown"
	for k, dst := range map[string]**uint64{"plannedJudgements": &c.PlannedJudgements, "plannedApplies": &c.PlannedApplies, "plannedVisits": &c.PlannedVisits, "rejectedRule1": &c.RejectedRule1, "rejectedRule2": &c.RejectedRule2, "fallbackLabels": &c.FallbackLabels, "extractsCreated": &c.ExtractsCreated, "extractsUpdated": &c.ExtractsUpdated, "extractsUnchanged": &c.ExtractsUnchanged, "extractsDeleted": &c.ExtractsDeleted} {
		if _, present := r[k]; present || normal {
			v, ok := domainNumber(r, k)
			if !ok {
				return invalid()
			}
			*dst = v
		}
	}
	a, ok := domainArray(r["scopes"])
	if !ok {
		return invalid()
	}
	rows := domainRows()
	out := &domainScopeOutcomes{}
	var chunks, merges uint64
	for _, v := range a {
		m, ok := v.(map[string]any)
		if !ok {
			return invalid()
		}
		row, ok := domainRow(m["row"])
		if !ok {
			return invalid()
		}
		s, ok := domainEnum(m["outcome"], "unchanged", "updated", "contract-failure", "deleted", "relabelled")
		if !ok {
			return invalid()
		}
		for _, k := range []string{"chunks", "merges"} {
			if _, present := m[k]; present || s == "updated" || s == "contract-failure" {
				n, valid := domainNumber(m, k)
				if !valid {
					return invalid()
				}
				if s == "updated" || s == "contract-failure" {
					dst := &chunks
					if k == "merges" {
						dst = &merges
					}
					if !domainAdd(dst, *n) {
						return invalid()
					}
				}
			}
		}
		if v, present := m["created"]; present || s == "updated" || s == "contract-failure" {
			if _, ok := v.(bool); !ok {
				return invalid()
			}
		}
		byRow := rows[row]
		switch s {
		case "unchanged":
			out.Unchanged++
			byRow.Unchanged++
		case "updated":
			out.Updated++
			byRow.Updated++
		case "contract-failure":
			out.ContractFailure++
			byRow.ContractFailure++
		case "deleted":
			out.Deleted++
			byRow.Deleted++
		case "relabelled":
			out.Relabelled++
			byRow.Relabelled++
		}
		rows[row] = byRow
	}
	count := uint64(len(a))
	d.Counters = c
	d.ScopeCount = &count
	d.ScopeOutcomes = out
	d.ScopesByRow = rows
	d.ReportedChunks = &chunks
	d.ReportedMerges = &merges
	d.State = "partial"
	if normal {
		b := true
		d.CustomerFound = &b
		d.State = "complete"
	}
	return d, normal, hold
}

func projectGuidance(d *domainResult, output map[string]any) (*domainResult, bool, bool) {
	a, ok := output["answer"].(map[string]any)
	if !ok {
		d.State = "unavailable"
		return d, false, false
	}
	invalid := func() (*domainResult, bool, bool) {
		return &domainResult{SchemaVersion: 1, Profile: d.Profile, State: "unsupported"}, false, false
	}
	found, ok := a["found"].(bool)
	if !ok {
		return invalid()
	}
	skipped, ok := domainArray(a["skipped"])
	if !ok {
		return invalid()
	}
	rows := map[string]uint64{"row1": 0, "row2": 0, "row3": 0, "row4": 0, "row5": 0, "row6": 0, "row7": 0, "row8": 0, "row9": 0}
	for _, v := range skipped {
		m, ok := v.(map[string]any)
		if !ok {
			return invalid()
		}
		row, ok := domainRow(m["row"])
		if !ok {
			return invalid()
		}
		if _, ok := domainEnum(m["reason"], "contract-failure"); !ok {
			return invalid()
		}
		rows[row]++
	}
	g := &domainGuidance{Found: found, SkippedCount: uint64(len(skipped)), SkippedContractFailureByRow: rows}
	if found {
		scope, ok := a["scope"].(map[string]any)
		if !ok {
			return invalid()
		}
		row, ok := domainNumber(scope, "row")
		if !ok || *row < 1 || *row > 9 {
			return invalid()
		}
		id, ok := domainNumber(a, "insightId")
		if !ok || *id == 0 {
			return invalid()
		}
		g.ScopeRow = row
		g.InsightID = id
	}
	d.Guidance = g
	d.State = "complete"
	return d, true, false
}
