package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"github.com/telmengedar/processor/internal/process"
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
	SkippedRows                 *[]uint64         `json:"skippedRows,omitempty"`
	Found                       bool              `json:"found"`
	ScopeRow                    *uint64           `json:"scopeRow,omitempty"`
	InsightID                   *uint64           `json:"insightId,omitempty"`
	SkippedCount                uint64            `json:"skippedCount"`
	SkippedContractFailureByRow map[string]uint64 `json:"skippedContractFailureByRow"`
}

type domainResult struct {
	FailedStages             *[][4]uint64                   `json:"failedStages,omitempty"`
	Measurements             *domainMeasurements            `json:"measurements,omitempty"`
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

func projectDomainV1(profile string, output map[string]any) (result *domainResult, available bool, hold bool) {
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
		return &domainResult{SchemaVersion: d.SchemaVersion, Profile: d.Profile, State: "unsupported"}, false, false
	}
	found, ok := a["found"].(bool)
	if !ok {
		return invalid()
	}
	skipped, ok := domainArray(a["skipped"])
	if !ok || d.Profile == "guidance-v2" && len(skipped) > 9 {
		return invalid()
	}
	ordered := make([]uint64, 0, len(skipped))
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
		if d.Profile == "guidance-v2" {
			if rows[row] != 0 {
				return invalid()
			}
			n, _ := domainInteger(m["row"])
			ordered = append(ordered, n)
		}
		rows[row]++
	}
	g := &domainGuidance{Found: found, SkippedCount: uint64(len(skipped)), SkippedContractFailureByRow: rows}
	if d.Profile == "guidance-v2" {
		g.SkippedRows = &ordered
		g.SkippedCount = uint64(len(ordered))
	}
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
		if d.Profile == "guidance-v2" {
			key, _ := domainRow(*row)
			if rows[key] != 0 {
				return invalid()
			}
		}
		g.ScopeRow = row
		g.InsightID = id
	}
	d.Guidance = g
	d.State = "complete"
	return d, true, false
}

type domainClassCounts struct {
	Eligible         uint64 `json:"eligible"`
	Facts            uint64 `json:"facts"`
	NotGeneralisable uint64 `json:"notGeneralisable"`
	ContractFailure  uint64 `json:"contractFailure"`
	InputTooLarge    uint64 `json:"inputTooLarge"`
}
type domainClasses struct {
	NewFeedback      domainClassCounts `json:"newFeedback"`
	ExistingFeedback domainClassCounts `json:"existingFeedback"`
}
type domainUnit struct {
	Class   string `json:"class"`
	Outcome string `json:"outcome"`
}
type domainUnits struct {
	Rating     *domainUnit `json:"rating,omitempty"`
	AtsComment *domainUnit `json:"atsComment,omitempty"`
	Override   *domainUnit `json:"override,omitempty"`
}
type domainMeasurements struct {
	Version      int            `json:"version"`
	Complete     bool           `json:"complete"`
	Classes      *domainClasses `json:"classes,omitempty"`
	Units        *domainUnits   `json:"units,omitempty"`
	ChunkBytes   *uint64        `json:"chunkBytes,omitempty"`
	StageCount   *uint64        `json:"stageCount,omitempty"`
	PackedStages *string        `json:"packedStages,omitempty"`
}
type domainStage struct {
	Row          byte
	Ordinal      uint16
	Kind         byte
	Attempts     byte
	ValidReplies byte
	Values       [9]uint16
	Available    bool
}

func decodeDomainStages(token string) ([]domainStage, bool) {
	if len(token) > 256*28 || len(token)%28 != 0 {
		return nil, false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(token)
	if err != nil || len(raw)%21 != 0 || base64.StdEncoding.EncodeToString(raw) != token {
		return nil, false
	}
	stages := make([]domainStage, 0, len(raw)/21)
	for i := 0; i < len(raw); i += 21 {
		b := raw[i : i+21]
		flags := b[2]
		s := domainStage{Row: b[0], Ordinal: uint16(b[1]) + 1, Kind: flags & 3, Attempts: (flags >> 2) & 3, ValidReplies: (flags >> 4) & 3, Available: flags&64 != 0}
		if flags&128 != 0 || s.Row < 1 || s.Row > 9 || s.Kind > 2 || s.Kind == 0 && s.Ordinal != 1 || s.Attempts < 1 || s.Attempts > 2 || s.ValidReplies > 2 || s.ValidReplies > s.Attempts {
			return nil, false
		}
		for n := range s.Values {
			s.Values[n] = binary.BigEndian.Uint16(b[3+n*2 : 5+n*2])
		}
		if s.Kind == 2 && s.Values[2] != 0 {
			return nil, false
		}
		if s.Kind != 2 && s.Values[2] > 20480 {
			return nil, false
		}
		sum := uint64(0)
		for _, v := range s.Values[4:] {
			sum += uint64(v)
		}
		if s.Available {
			if s.ValidReplies == 0 || sum != uint64(s.Values[3]) {
				return nil, false
			}
		} else if sum != 0 || s.ValidReplies != 0 {
			return nil, false
		}
		if len(stages) == 0 {
			if s.Ordinal != 1 {
				return nil, false
			}
		} else {
			prev := stages[len(stages)-1]
			if s.Ordinal != 1 && (s.Row != prev.Row || s.Ordinal != prev.Ordinal+1 || prev.Kind == 0 || !prev.Available) {
				return nil, false
			}
		}
		stages = append(stages, s)
	}
	return stages, true
}
func encodeDomainStages(stages []domainStage) string {
	raw := make([]byte, len(stages)*21)
	for i, s := range stages {
		b := raw[i*21 : (i+1)*21]
		b[0] = s.Row
		b[1] = byte(s.Ordinal - 1)
		b[2] = s.Kind | (s.Attempts << 2) | (s.ValidReplies << 4)
		if s.Available {
			b[2] |= 64
		}
		for n, v := range s.Values {
			binary.BigEndian.PutUint16(b[3+n*2:5+n*2], v)
		}
	}
	return base64.StdEncoding.EncodeToString(raw)
}
func projectDomain(profile string, output map[string]any) (*domainResult, bool, bool) {
	if profile == "guidance-v2" {
		return projectGuidance(&domainResult{SchemaVersion: 2, Profile: profile, State: "unsupported"}, output)
	}
	base := profile
	if profile == "ingest-v2" {
		base = "ingest-v1"
	} else if profile == "consolidation-v2" {
		base = "consolidation-v1"
	} else {
		return projectDomainV1(profile, output)
	}
	d, baseAvailable, hold := projectDomainV1(base, output)
	d.Profile = profile
	d.SchemaVersion = 2
	if d.State == "unsupported" || d.State == "unavailable" {
		return d, false, hold
	}
	receipt, _ := output["receipt"].(map[string]any)
	value, present := receipt["measurements"]
	if !present {
		d.State = "partial"
		return d, false, hold
	}
	m, ok := value.(map[string]any)
	if !ok {
		return &domainResult{SchemaVersion: 2, Profile: profile, State: "unsupported"}, false, hold
	}
	unsupported := func() (*domainResult, bool, bool) {
		return &domainResult{SchemaVersion: 2, Profile: profile, State: "unsupported"}, false, hold
	}
	version, ok := domainInteger(m["version"])
	if !ok {
		return unsupported()
	}
	complete, ok := m["complete"].(bool)
	if !ok {
		return unsupported()
	}
	metadataComplete := true
	metrics := &domainMeasurements{Version: int(version), Complete: complete}
	if profile == "ingest-v2" {
		if version != 1 {
			return unsupported()
		}
		classes, ok := m["classes"].(map[string]any)
		if !ok {
			return unsupported()
		}
		c := &domainClasses{}
		for name, dst := range map[string]*domainClassCounts{"newFeedback": &c.NewFeedback, "existingFeedback": &c.ExistingFeedback} {
			row, ok := classes[name].(map[string]any)
			if !ok {
				return unsupported()
			}
			for key, p := range map[string]*uint64{"eligible": &dst.Eligible, "facts": &dst.Facts, "notGeneralisable": &dst.NotGeneralisable, "contractFailure": &dst.ContractFailure, "inputTooLarge": &dst.InputTooLarge} {
				n, valid := domainInteger(row[key])
				if !valid {
					return unsupported()
				}
				*p = n
			}
			sum := uint64(0)
			for _, n := range []uint64{dst.Facts, dst.NotGeneralisable, dst.ContractFailure, dst.InputTooLarge} {
				if !domainAdd(&sum, n) {
					return unsupported()
				}
			}
			if dst.Eligible > 3 || sum > dst.Eligible || complete && sum != dst.Eligible {
				return unsupported()
			}
		}
		units, ok := m["units"].(map[string]any)
		if !ok || len(units) > 3 {
			return unsupported()
		}
		u := &domainUnits{}
		for key, dst := range map[string]**domainUnit{"rating": &u.Rating, "atsComment": &u.AtsComment, "override": &u.Override} {
			if value, present := units[key]; present {
				row, ok := value.(map[string]any)
				if !ok {
					return unsupported()
				}
				class, ok := domainEnum(row["class"], "newFeedback", "existingFeedback")
				if !ok {
					return unsupported()
				}
				outcome, ok := domainEnum(row["outcome"], "facts", "notGeneralisable", "contractFailure", "inputTooLarge")
				if !ok {
					return unsupported()
				}
				*dst = &domainUnit{Class: class, Outcome: outcome}
			}
		}
		for key := range units {
			if key != "rating" && key != "atsComment" && key != "override" {
				return unsupported()
			}
		}
		counts := map[string]domainClassCounts{"newFeedback": {}, "existingFeedback": {}}
		for _, unit := range []*domainUnit{u.Rating, u.AtsComment, u.Override} {
			if unit == nil {
				continue
			}
			row := counts[unit.Class]
			switch unit.Outcome {
			case "facts":
				row.Facts++
			case "notGeneralisable":
				row.NotGeneralisable++
			case "contractFailure":
				row.ContractFailure++
			case "inputTooLarge":
				row.InputTooLarge++
			}
			counts[unit.Class] = row
		}
		for name, want := range map[string]domainClassCounts{"newFeedback": c.NewFeedback, "existingFeedback": c.ExistingFeedback} {
			got := counts[name]
			if got.Facts != want.Facts || got.NotGeneralisable != want.NotGeneralisable || got.ContractFailure != want.ContractFailure || got.InputTooLarge != want.InputTooLarge {
				return unsupported()
			}
		}
		if c.NewFeedback.Eligible+c.ExistingFeedback.Eligible > 3 {
			return unsupported()
		}
		metrics.Classes = c
		metrics.Units = u
	} else {
		if version != 2 {
			return unsupported()
		}
		chunk, ok := domainNumber(m, "chunkBytes")
		if !ok || *chunk != 20480 {
			return unsupported()
		}
		token, ok := m["packedStages"].(string)
		if !ok {
			return unsupported()
		}
		stages, ok := decodeDomainStages(token)
		if !ok {
			return unsupported()
		}
		packed := encodeDomainStages(stages)
		count := uint64(len(stages))
		scopes, valid := domainArray(receipt["scopes"])
		if !valid {
			return unsupported()
		}
		failures := make([][4]uint64, 0)
		for i, value := range scopes {
			scope, valid := value.(map[string]any)
			if !valid {
				return unsupported()
			}
			kindValue, hasKind := scope["failedStageKind"]
			ordinalValue, hasOrdinal := scope["failedStageOrdinal"]
			if !hasKind || !hasOrdinal {
				if hasKind {
					if _, valid := domainEnum(kindValue, "none", "single", "chunk", "merge"); !valid {
						return unsupported()
					}
				}
				if hasOrdinal {
					if n, valid := domainInteger(ordinalValue); !valid || n > 256 {
						return unsupported()
					}
				}
				metadataComplete = false
				continue
			}
			kind, valid := domainEnum(kindValue, "none", "single", "chunk", "merge")
			if !valid {
				return unsupported()
			}
			ordinal, valid := domainInteger(ordinalValue)
			if !valid || ordinal > 256 {
				return unsupported()
			}
			if kind == "none" {
				if ordinal != 0 || scope["outcome"] == "contract-failure" {
					return unsupported()
				}
				continue
			}
			if ordinal == 0 || kind == "single" && ordinal != 1 || scope["outcome"] != "contract-failure" {
				return unsupported()
			}
			row, valid := domainInteger(scope["row"])
			if !valid || row < 1 || row > 9 {
				return unsupported()
			}
			code := uint64(0)
			if kind == "chunk" {
				code = 1
			} else if kind == "merge" {
				code = 2
			}
			failures = append(failures, [4]uint64{uint64(i + 1), row, code, ordinal})
			if len(failures) > 256 || len(failures) > len(stages) {
				return unsupported()
			}
		}
		if metadataComplete {
			d.FailedStages = &failures
		}
		metrics.ChunkBytes = chunk
		metrics.StageCount = &count
		metrics.PackedStages = &packed
	}
	d.Measurements = metrics
	if profile == "consolidation-v2" && d.ReceiptStatus == "unknown" && d.Counters != nil {
		c := d.Counters
		baseAvailable = c.PlannedJudgements != nil && c.PlannedApplies != nil && c.PlannedVisits != nil && c.RejectedRule1 != nil && c.RejectedRule2 != nil && c.FallbackLabels != nil && c.ExtractsCreated != nil && c.ExtractsUpdated != nil && c.ExtractsUnchanged != nil && c.ExtractsDeleted != nil
	}
	if baseAvailable && complete && metadataComplete {
		d.State = "complete"
	}
	if !complete || !metadataComplete {
		d.State = "partial"
	}
	body, err := json.Marshal(d)
	if err != nil || len(body) > 16<<10 {
		return unsupported()
	}
	return d, baseAvailable && complete && metadataComplete, hold
}

func boundDomainReceipt(r receipt) receipt {
	if r.Domain == nil {
		return r
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 16<<10 {
		r.Domain = &domainResult{SchemaVersion: r.Domain.SchemaVersion, Profile: r.Domain.Profile, State: "unsupported"}
		r.DomainMeasurementsAvailable = false
	}
	return r
}

type setupScalars struct {
	status                                                    string
	created, updated, unchanged, added, edgesUpdated, removed int
}

func setupProjection(s *process.Snapshot, g *pinnedGraph, response process.Response, attempts int) (map[string]any, bool) {
	if s.ID != g.o.processID || s.Hash != g.o.processHash || g.o.domainProfile != "setup-v1" || !validDomainBinding(g.o, compiledDomainBindings) || g.applies != 1 || g.applyInvocations != 1 || g.drift || g.unknown || attempts != 0 || response.Error != nil || response.Status != "completed" || len(response.Output) != 1 || response.Output["receipt"] == nil || len(response.Trace) != 3 || g.setup == nil {
		return nil, false
	}
	ids := []int64{155581, 155583, 155584}
	keys := []string{"setup", "setup_apply", "setup_done"}
	kinds := []string{"code", "action", "return"}
	for i, t := range response.Trace {
		step, ok := s.Steps[t.StepID]
		if !ok || t.StepID != ids[i] || t.Key != keys[i] || t.Kind != kinds[i] || step.Key != keys[i] || step.Kind != kinds[i] || t.Hash != s.Hashes[t.StepID] || t.Outcome != "completed" || t.Error != nil {
			return nil, false
		}
		if i == 0 && t.StepID != s.Definition.Entry {
			return nil, false
		}
		if i == 1 && (step.Tool != 155580 || s.Tools[step.Tool].Builtin != "graphApply" || len(t.Offered) != 1 || t.Offered[0] != step.Tool) {
			return nil, false
		}
	}
	last := s.Steps[155584]
	apply := s.Steps[155583]
	if !setupLiteralBinding(last.Output, "receipt", "transport", "receipt") || !setupLiteralBinding(apply.Exports, "receipt", "result", "value") || len(s.Definition.Outputs) != 1 || s.Definition.Outputs["receipt"].Type != "object" {
		return nil, false
	}
	c := g.setup
	if c.status != "COMPLETED" {
		return nil, false
	}
	for _, n := range []int{c.created, c.updated, c.unchanged, c.added, c.edgesUpdated, c.removed} {
		if _, valid := domainInteger(n); !valid {
			return nil, false
		}
	}
	return map[string]any{"receipt": map[string]any{"status": c.status, "nodesCreated": c.created, "nodesUpdated": c.updated, "nodesUnchanged": c.unchanged, "edgesAdded": c.added, "edgesUpdated": c.edgesUpdated, "edgesRemoved": c.removed}}, true
}

func setupLiteralBinding(value any, key, source, path string) bool {
	object, ok := value.(map[string]any)
	if !ok || len(object) != 1 {
		return false
	}
	binding, ok := object[key].(map[string]any)
	return ok && len(binding) == 2 && binding["source"] == source && binding["path"] == path
}
