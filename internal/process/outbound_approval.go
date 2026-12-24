package process

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"
)

const (
	approvalWindow  = 300 * time.Second
	decisionApprove = "approve"
	decisionDeny    = "deny"
)

// OutboundTestReceipt is the test receiver's acknowledgement and when it arrived.
type OutboundTestReceipt struct {
	OperationKey string    `json:"operationKey"`
	RecordHash   string    `json:"recordHash"`
	ReceiptID    string    `json:"receiptId"`
	Status       string    `json:"status"`
	CompletedAt  time.Time `json:"completedAt"`
}

// ApprovalTest is the test receiver a record went to and its acknowledgement.
type ApprovalTest struct {
	OutboundTarget
	Receipt OutboundTestReceipt `json:"receipt"`
}

// ApprovalRequest is the frozen, channel-neutral request an approver decides on.
type ApprovalRequest struct {
	ApprovalID  string             `json:"approvalId"`
	EffectID    string             `json:"effectId"`
	TaskID      string             `json:"taskId"`
	Process     Identity           `json:"process"`
	ProfileHash string             `json:"profileHash"`
	Record      json.RawMessage    `json:"record"`
	RecordHash  string             `json:"recordHash"`
	Test        ApprovalTest       `json:"test"`
	Real        OutboundRealTarget `json:"real"`
	ExpiresAt   time.Time          `json:"expiresAt"`
	RequestHash string             `json:"requestHash"`
}

// ApprovalDecision is the approver's answer to one request.
type ApprovalDecision struct {
	ApprovalID string `json:"approvalId"`
	Decision   string `json:"decision"`
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (t *callerTask) awaitApproval(ctx context.Context, request ApprovalRequest, state *OutboundState, usage TaskUsage, generated bool) (string, time.Time, *Error) {
	t.mu.Lock()
	t.expireLocked()
	if ctx.Err() != nil {
		code := t.contextCodeLocked()
		t.mu.Unlock()
		return "", time.Time{}, failure(code, "caller task stopped")
	}
	request.TaskID = t.id
	request.ExpiresAt = request.Test.Receipt.CompletedAt.Add(approvalWindow)
	if latest := t.deadline.Add(-outboundSendBound); latest.Before(request.ExpiresAt) {
		request.ExpiresAt = latest
	}
	request.RequestHash = hashJSON(request)
	decided := make(chan struct{})
	t.approval, t.decided = &request, decided
	state.State, state.ApprovalID, state.ExpiresAt = outboundAwaitingApproval, request.ApprovalID, &request.ExpiresAt
	published := *state
	t.event.Outbound, t.event.Approval = &published, &request
	t.event.Process, t.event.Generated = &request.Process, generated
	t.event.Outcome = outboundAwaitingApproval
	t.event.Usage = usage
	t.event.ElapsedMS = time.Since(t.started).Milliseconds()
	t.publishLocked()
	t.mu.Unlock()
	expiry := time.NewTimer(time.Until(request.ExpiresAt))
	defer expiry.Stop()
	select {
	case <-decided:
	case <-expiry.C:
	case <-ctx.Done():
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.event.Approval = nil
	if ctx.Err() != nil {
		return "", time.Time{}, failure(t.contextCodeLocked(), "caller task stopped")
	}
	t.event.Outcome = "running"
	t.publishLocked()
	return t.verdict, t.decidedAt, nil
}

func (t *callerTask) openApprovalLocked() (*ApprovalRequest, error) {
	t.expireLocked()
	if t.approval != nil && t.verdict == "" && !time.Now().Before(t.approval.ExpiresAt) {
		return nil, failure("approval_expired", "approval request expired")
	}
	if t.approval == nil || t.verdict != "" || t.done || t.stopCode != "" {
		return nil, failure("approval_unavailable", "no approval request is open")
	}
	return t.approval, nil
}

// Approval returns the task's open approval request.
func (c *TaskController) Approval(id string) (ApprovalRequest, error) {
	t, err := c.lookup(id)
	if err != nil {
		return ApprovalRequest{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	request, err := t.openApprovalLocked()
	if err != nil {
		return ApprovalRequest{}, err
	}
	return *request, nil
}

// Decide takes the one decision on the task's open approval request.
func (c *TaskController) Decide(id string, decision ApprovalDecision) error {
	if decision.Decision != decisionApprove && decision.Decision != decisionDeny {
		return failure("invalid_request", "decision must be approve or deny")
	}
	t, err := c.lookup(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	request, err := t.openApprovalLocked()
	if err != nil {
		return err
	}
	if request.ApprovalID != decision.ApprovalID {
		return failure("approval_unavailable", "no such approval request is open")
	}
	t.verdict, t.decidedAt = decision.Decision, time.Now()
	t.event.Approval = nil
	t.event.Outcome = "running"
	close(t.decided)
	t.publishLocked()
	return nil
}
