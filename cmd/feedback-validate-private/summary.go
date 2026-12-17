package main

import (
	"bytes"
	"encoding/json"
	"io"
)

type lexicalUnit struct {
	LexicalClass     string `json:"lexicalClass"`
	OldTextAvailable bool   `json:"oldTextAvailable"`
}
type lexicalUnits struct {
	Rating     *lexicalUnit `json:"rating,omitempty"`
	AtsComment *lexicalUnit `json:"atsComment,omitempty"`
	Override   *lexicalUnit `json:"override,omitempty"`
}
type inventorySummary struct {
	Rows                  []rowInventory `json:"rows"`
	FallbackLabelCustomer bool           `json:"fallbackLabelCustomer"`
	Complete              bool           `json:"complete"`
}
type locationSummary struct {
	JobsChecked       int `json:"jobsChecked"`
	NoAreaJobs        int `json:"noAreaJobs"`
	UnmappedStateJobs int `json:"unmappedStateJobs"`
}
type phaseSummary struct {
	Complete                    bool              `json:"complete"`
	Units                       *lexicalUnits     `json:"units,omitempty"`
	Inventory                   *inventorySummary `json:"inventory,omitempty"`
	Feedback                    *feedbackSizes    `json:"feedback,omitempty"`
	RejectedRule1               int               `json:"rejectedRule1,omitempty"`
	RejectedRule2               int               `json:"rejectedRule2,omitempty"`
	EligibleABScopes            *int              `json:"eligibleABScopes,omitempty"`
	SemanticAssessmentExercised bool              `json:"semanticAssessmentExercised"`
	ABExercised                 bool              `json:"abExercised"`
	Guidance                    *structuralMatch  `json:"guidance,omitempty"`
	ScopeRow                    int               `json:"scopeRow,omitempty"`
	SkippedRows                 []int             `json:"skippedRows,omitempty"`
	Locations                   *locationSummary  `json:"locations,omitempty"`
}
type phaseReceipt struct {
	Version             int                   `json:"version"`
	CampaignOrdinal     int                   `json:"campaignOrdinal"`
	JobOrdinal          int                   `json:"jobOrdinal,omitempty"`
	SnapshotOrdinal     int                   `json:"snapshotOrdinal,omitempty"`
	Summary             phaseSummary          `json:"summary"`
	Reads               map[string]readMetric `json:"reads"`
	NativeReadAttempts  int                   `json:"nativeReadAttempts"`
	NativeReadCompleted int                   `json:"nativeReadCompleted"`
}

func safePhaseSummary(raw []byte, o options, metrics map[string]readMetric, reads int) (phaseReceipt, error) {
	var envelope struct {
		Summary phaseSummary `json:"summary"`
	}
	fail := func() (phaseReceipt, error) { return phaseReceipt{}, errPhase }
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) > 16384 || d.Decode(&envelope) != nil || d.Decode(new(any)) != io.EOF {
		return fail()
	}
	s := envelope.Summary
	if !s.Complete || s.ABExercised || s.SemanticAssessmentExercised || s.ScopeRow < 0 || s.ScopeRow > 9 || s.RejectedRule1 < 0 || s.RejectedRule2 < 0 {
		return fail()
	}
	if s.Inventory != nil {
		if len(s.Inventory.Rows) != 9 || !s.Inventory.Complete {
			return fail()
		}
		total := 0
		for _, row := range s.Inventory.Rows {
			if row.Valid < 0 || row.ContractFailure < 0 {
				return fail()
			}
			total += row.Valid + row.ContractFailure
		}
		if total > 5000 {
			return fail()
		}
	}
	if s.Feedback != nil {
		v := s.Feedback
		if !v.Complete || v.MaxNodeBytes < 0 || v.MaxNodeBytes > 1280 || v.Over1280Count != 0 || v.MaxListedRowBytes < 0 {
			return fail()
		}
	}
	if s.Guidance != nil {
		v := s.Guidance
		if !v.Checked || !v.Matches || v.ForeignCustomerCount != 0 || v.DuplicateCount != 0 {
			return fail()
		}
		for _, hits := range v.RowHits {
			if hits < 0 || hits > 1 {
				return fail()
			}
		}
	}
	if s.Locations != nil {
		v := s.Locations
		if v.JobsChecked < 0 || v.JobsChecked > 43 || v.NoAreaJobs < 0 || v.NoAreaJobs > v.JobsChecked || v.UnmappedStateJobs < 0 || v.UnmappedStateJobs > v.JobsChecked {
			return fail()
		}
	}
	if s.EligibleABScopes != nil && (*s.EligibleABScopes < 0 || *s.EligibleABScopes > 5000) {
		return fail()
	}
	if s.Units != nil {
		for _, unit := range []*lexicalUnit{s.Units.Rating, s.Units.AtsComment, s.Units.Override} {
			if unit == nil {
				continue
			}
			switch unit.LexicalClass {
			case "newText", "editedText", "sameText", "unavailable":
			default:
				return fail()
			}
		}
	}
	for _, row := range s.SkippedRows {
		if row < 1 || row > 9 {
			return fail()
		}
	}
	if o.phase == "before-ingest" && s.Units == nil || o.phase == "after-customer" && (s.Inventory == nil || s.Feedback == nil) || o.phase == "guidance" && (s.Guidance == nil || s.Locations == nil) {
		return fail()
	}
	return phaseReceipt{1, o.customerOrdinal, o.jobOrdinal, o.snapshotOrdinal, s, metrics, reads, reads}, nil
}
