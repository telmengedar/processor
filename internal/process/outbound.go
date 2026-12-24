package process

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
)

const (
	outboundRecordBound    = 4096
	outboundIsolationBound = 256
	outboundTestPassed     = "test_passed"
	outboundTestFailed     = "test_failed"
)

// OutboundProfile is the administrator-pinned outbound section of an operator profile.
type OutboundProfile struct {
	Test OutboundTarget `json:"test"`
}

// OutboundTarget is one pinned receiver and the administrator's statement of how it is isolated.
type OutboundTarget struct {
	URL       string `json:"url"`
	Isolation string `json:"isolation"`
}

// OutboundState is the native record of a task's outbound attempt, never written by a model.
type OutboundState struct {
	State         string `json:"state"`
	RecordHash    string `json:"recordHash"`
	TestReceiptID string `json:"testReceiptId,omitempty"`
}

func (t OutboundTarget) admissible() bool {
	target, err := url.Parse(t.URL)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil || strings.ContainsAny(t.URL, "?#") {
		return false
	}
	if port := target.Port(); port != "" {
		if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
			return false
		}
	}
	return strings.TrimSpace(t.Isolation) != "" && len(t.Isolation) <= outboundIsolationBound
}

func (e *Engine) outboundRecord(ctx context.Context, args map[string]any) any {
	s := e.scope
	if e.caller == nil || s == nil || s.depth != 1 {
		return map[string]any{"ok": false, "error": failure("tool_not_allowed", "only a task's process may send an outbound record")}
	}
	record, err := json.Marshal(args)
	if err != nil || len(record) > outboundRecordBound {
		return map[string]any{"ok": false, "error": failure("tool_input", "outbound record exceeds 4096 bytes")}
	}
	effect := rand.Text()
	state := &OutboundState{State: outboundTestFailed, RecordHash: Hash(string(record))}
	stop := failure("outbound_test_failed", "the test receiver did not acknowledge the record")
	if receipt, sent := s.operator.sender.send(ctx, "test-"+effect, record); sent {
		state.State, state.TestReceiptID = outboundTestPassed, receipt
		stop = failure("needs_authority", "no authority is configured to send the tested record further")
	}
	s.outbound, s.controlError = state, stop
	e.caller.reportOutbound(state)
	slog.InfoContext(ctx, "outbound test send", "state", state.State, "effectId", effect, "recordSha256", state.RecordHash, "testReceiptId", state.TestReceiptID)
	return map[string]any{"ok": false, "error": stop}
}
