package process

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
)

const rejectionName = "Rejected process revision"
const positiveName = "Task feedback"

type processFeedback struct {
	Version    int      `json:"version"`
	Realm      string   `json:"realm"`
	Principal  int64    `json:"principal"`
	Descriptor Member   `json:"descriptor"`
	Process    Identity `json:"process"`
	Accepted   bool     `json:"accepted"`
	Comment    string   `json:"comment"`
	RunID      int64    `json:"runId,omitempty"`
}

func (o *Operator) feedbackBinding(cap Capability, accepted bool, comment string, run int64) processFeedback {
	return processFeedback{Version: 1, Realm: o.Profile.Realm, Principal: o.Profile.PrincipalID, Descriptor: Member{ID: cap.DescriptorID, SHA256: cap.DescriptorHash}, Process: cap.Process, Accepted: accepted, Comment: comment, RunID: run}
}
func (o *Operator) validFeedback(cap Capability, feedback processFeedback) bool {
	return feedback.Version == 1 && feedback.Realm == o.Profile.Realm && feedback.Principal == o.Profile.PrincipalID && feedback.Descriptor == (Member{ID: cap.DescriptorID, SHA256: cap.DescriptorHash}) && feedback.Process == cap.Process
}

func (o *Operator) positiveExperience(ctx context.Context, cap Capability) (int64, FeedbackEvidence, error) {
	rows, err := o.Store.TaskRecords(ctx, "process-feedback", o.Profile.ControlRoot, cap.DescriptorID, 1, positiveName)
	if err != nil || len(rows) > 1 {
		return 0, FeedbackEvidence{}, failure("registry_unavailable", "positive experience lookup failed")
	}
	if len(rows) == 0 {
		return 0, FeedbackEvidence{}, nil
	}
	row, err := o.privateNode(ctx, rows[0].ID, o.Profile.ControlRoot, "process-feedback")
	if err != nil || row.Name != positiveName || len(row.Content) == 0 || len(row.Content) > 16<<10 {
		return 0, FeedbackEvidence{}, failure("registry_unavailable", "positive experience is incomplete or unreadable")
	}
	var evidence processFeedback
	if decode(row.Content, &evidence) != nil || !o.validFeedback(cap, evidence) || !evidence.Accepted || evidence.RunID <= 0 || len(evidence.Comment) > 1024 {
		return 0, FeedbackEvidence{}, failure("registry_unavailable", "positive experience binding mismatch")
	}
	links, err := o.Store.Links(ctx, row.ID)
	if err != nil || !hasRecordLink(links, row.ID, cap.DescriptorID) {
		return 0, FeedbackEvidence{}, failure("registry_unavailable", "positive experience link unavailable")
	}
	return row.ID, FeedbackEvidence{Accepted: true, Comment: evidence.Comment}, nil
}

func (o *Operator) rejection(ctx context.Context, cap Capability) (bool, error) {
	records, err := o.Store.TaskRecords(ctx, "process-feedback", o.Profile.ControlRoot, cap.DescriptorID, 1, rejectionName)
	if err != nil {
		return false, failure("registry_unavailable", "revision rejection lookup failed")
	}
	for _, row := range records {
		record, err := o.privateNode(ctx, row.ID, o.Profile.ControlRoot, "process-feedback")
		if err != nil || record.Name != rejectionName || len(record.Content) == 0 || len(record.Content) > 16<<10 {
			return false, failure("registry_unavailable", "revision rejection is incomplete or unreadable")
		}
		var feedback processFeedback
		if decode(record.Content, &feedback) != nil || !o.validFeedback(cap, feedback) || feedback.Accepted {
			return false, failure("registry_unavailable", "revision rejection binding mismatch")
		}
		links, err := o.Store.Links(ctx, record.ID)
		if err != nil || !hasRecordLink(links, record.ID, cap.DescriptorID) {
			return false, failure("registry_unavailable", "revision rejection link unavailable")
		}
		return true, nil
	}
	return false, nil
}

func (o *Operator) recordRejection(ctx context.Context, cap Capability, reason string, runID int64) (Member, error) {
	expected := o.feedbackBinding(cap, false, reason, runID)
	body, _ := json.Marshal(expected)
	if len(body) > 16<<10 {
		return Member{}, failure("tool_input", "negative feedback exceeds control record bound")
	}
	id, err := o.Store.CreateTaskNode(ctx, "process-feedback", rejectionName, o.Profile.ControlRoot, 0)
	marker := Member{ID: id, SHA256: Hash(string(body))}
	if err != nil {
		return marker, failure("feedback_unknown", "negative feedback allocation is uncertain")
	}
	n, err := o.privateNode(ctx, id, o.Profile.ControlRoot, "process-feedback")
	if err != nil || n.Name != rejectionName || n.Content != "" {
		return marker, failure("feedback_unknown", "negative feedback allocation "+strconv.FormatInt(id, 10)+" is unverified")
	}
	if err = o.Store.LinkProcessNodes(ctx, Edge{Source: id, Target: cap.DescriptorID, LinkType: "None"}); err != nil {
		return marker, failure("feedback_unknown", "negative feedback link was not confirmed")
	}
	links, err := o.Store.Links(ctx, id)
	if err != nil || !hasRecordLink(links, id, cap.DescriptorID) {
		return marker, failure("feedback_unknown", "negative feedback link readback failed")
	}
	target, err := o.privateNode(ctx, cap.DescriptorID, o.Profile.RegistryRoot, "process-capability")
	if err != nil || Hash(target.Content) != cap.DescriptorHash {
		return marker, failure("definition_changed", "negative feedback revision changed")
	}
	_ = o.Store.SetProcessContent(ctx, id, string(body))
	observed, readErr := o.privateNode(ctx, id, o.Profile.ControlRoot, "process-feedback")
	if readErr != nil || Hash(observed.Content) != marker.SHA256 {
		return marker, failure("feedback_unknown", "negative feedback record "+strconv.FormatInt(id, 10)+" commit requires reconciliation")
	}
	return marker, nil
}

func (o *Operator) withdrawGeneratedTools(ctx context.Context, ran []taskCodeTool) error {
	if len(ran) == 0 {
		return nil
	}
	registry, err := o.readToolRegistry(ctx)
	if err != nil {
		return err
	}
	for _, record := range registry.records {
		if record.status != "active" || !slices.ContainsFunc(ran, func(t taskCodeTool) bool { return t.Hash == record.Code.SHA256 }) {
			continue
		}
		attempts, err := o.Store.TaskRecords(ctx, toolAttemptType, o.Profile.ControlRoot, record.id, 1)
		if err != nil {
			return failure("registry_unavailable", "tool generation record lookup failed")
		}
		if len(attempts) == 0 {
			continue
		}
		if err = o.changeRecordStatus(ctx, record.id, registrationType, "retired"); err != nil {
			return err
		}
	}
	return nil
}
