package process

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var percentTriplet = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

const (
	outboundRecordBound = 4096
	outboundLabelBound  = 256

	outboundTestPassed       = "test_passed"
	outboundTestFailed       = "test_failed"
	outboundAwaitingApproval = "awaiting_approval"
	outboundDenied           = "denied"
	outboundExpired          = "expired"
	outboundSending          = "sending"
	outboundSent             = "sent"
	outboundUnknown          = "unknown"
	outboundBlocked          = "blocked"
)

// OutboundProfile is the administrator-pinned outbound section of an operator profile.
type OutboundProfile struct {
	Test  OutboundTarget      `json:"test"`
	Real  *OutboundRealTarget `json:"real,omitempty"`
	Teams *OutboundTeams      `json:"teams,omitempty"`
}

// OutboundTarget is the pinned test receiver and the administrator's statement of how it is isolated.
type OutboundTarget struct {
	URL       string `json:"url"`
	Isolation string `json:"isolation"`
}

// OutboundRealTarget is the pinned real receiver and what it is for.
type OutboundRealTarget struct {
	URL     string `json:"url"`
	Purpose string `json:"purpose"`
}

// OutboundCredentials are the process-environment secrets of an outbound profile.
type OutboundCredentials struct {
	Test     string
	Real     string
	Approver string
	Teams    string
}

// OutboundState is the native record of a task's outbound attempt, never written by a model.
type OutboundState struct {
	State         string     `json:"state"`
	RecordHash    string     `json:"recordHash"`
	TestReceiptID string     `json:"testReceiptId,omitempty"`
	ApprovalID    string     `json:"approvalId,omitempty"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
	ReceiptID     string     `json:"receiptId,omitempty"`
	NoteID        int64      `json:"noteId,omitempty"`
	OperationKey  string     `json:"operationKey,omitempty"`
}

func admissibleTarget(address, label string) bool {
	return admissibleAddress(address) && strings.TrimSpace(label) != "" && len(label) <= outboundLabelBound
}

func admissibleAddress(address string) bool {
	target, err := url.Parse(address)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || strings.ContainsFunc(target.Hostname(), func(r rune) bool { return r > unicode.MaxASCII }) || target.User != nil || strings.ContainsAny(address, "?#") {
		return false
	}
	if port := target.Port(); port != "" {
		if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
			return false
		}
	}
	return true
}

func canonicalAddress(address string) string {
	target, _ := url.Parse(address)
	host := strings.TrimSuffix(strings.ToLower(target.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	}
	port := uint64(443)
	if given := target.Port(); given != "" {
		port, _ = strconv.ParseUint(given, 10, 16)
	}
	path := percentTriplet.ReplaceAllStringFunc(target.EscapedPath(), func(triplet string) string {
		value, _ := strconv.ParseUint(triplet[1:], 16, 8)
		if c := byte(value); c < utf8.RuneSelf && (unicode.IsLetter(rune(c)) || unicode.IsDigit(rune(c)) || strings.IndexByte("-._~", c) >= 0) {
			return string(rune(c))
		}
		return strings.ToUpper(triplet)
	})
	canonical := "https://" + net.JoinHostPort(host, strconv.FormatUint(port, 10))
	reference, _ := url.Parse(canonical + path)
	return canonical + cmp.Or((&url.URL{}).ResolveReference(reference).EscapedPath(), "/")
}

func (e *Engine) outboundRecord(ctx context.Context, args map[string]any) any {
	s := e.scope
	if e.caller == nil || s == nil || s.depth != 1 {
		return map[string]any{"ok": false, "error": failure("tool_not_allowed", "only a task's process may send an outbound record")}
	}
	if s.outbound != nil {
		return map[string]any{"ok": false, "error": failure("tool_not_allowed", "this task already used its one outbound attempt")}
	}
	record, err := json.Marshal(args)
	if err != nil || len(record) > outboundRecordBound {
		return map[string]any{"ok": false, "error": failure("tool_input", "outbound record exceeds 4096 bytes")}
	}
	effect := newUUID()
	s.outbound = &OutboundState{State: outboundTestFailed, RecordHash: Hash(string(record))}
	stop := e.attemptOutbound(ctx, effect, record)
	s.controlError = stop
	e.caller.reportOutbound(*s.outbound)
	slog.InfoContext(ctx, "outbound attempt", "state", s.outbound.State, "effectId", effect, "recordSha256", s.outbound.RecordHash, "testReceiptId", s.outbound.TestReceiptID, "approvalId", s.outbound.ApprovalID, "noteId", s.outbound.NoteID, "receiptId", s.outbound.ReceiptID)
	if stop != nil {
		return map[string]any{"ok": false, "error": stop}
	}
	return map[string]any{"ok": true, "value": map[string]any{"state": s.outbound.State, "recordHash": s.outbound.RecordHash, "receiptId": s.outbound.ReceiptID}}
}

func (e *Engine) attemptOutbound(ctx context.Context, effect string, record []byte) *Error {
	s := e.scope
	o, state := s.operator, s.outbound
	target := o.Profile.Outbound.Real
	name := ""
	if target != nil {
		name = outboundNoteName(target.URL, record)
		open, err := o.openNotes(ctx, name)
		if err != nil {
			state.State = outboundBlocked
			return failure("registry_unavailable", "earlier outbound notes could not be checked")
		}
		if len(open) > 0 {
			state.State, state.NoteID = outboundBlocked, open[0].ID
			return failure("outbound_blocked", "an earlier send of this record is unresolved")
		}
	}
	testKey := "test-" + effect
	receipt, sent := o.sender.send(ctx, testKey, record)
	if !sent {
		return failure("outbound_test_failed", "the test receiver did not acknowledge the record")
	}
	state.State, state.TestReceiptID = outboundTestPassed, receipt
	if target == nil {
		return failure("needs_authority", "no authority is configured to send the tested record further")
	}
	identity := Identity{ID: s.snapshot.ID, Name: s.snapshot.Name, Hash: s.snapshot.Hash}
	test := OutboundTestReceipt{OperationKey: testKey, RecordHash: state.RecordHash, ReceiptID: receipt, Status: outboundAckStatus, CompletedAt: time.Now()}
	request := ApprovalRequest{ApprovalID: newUUID(), EffectID: effect, Process: identity, ProfileHash: hashJSON(o.Profile), Record: record, RecordHash: state.RecordHash, Test: ApprovalTest{OutboundTarget: o.Profile.Outbound.Test, Receipt: test}, Real: *target}
	verdict, evidence, stopped := e.caller.awaitApproval(ctx, o.channel, request, state, *s.budget, s.generated)
	switch {
	case stopped != nil:
		state.State = outboundTestPassed
		return stopped
	case verdict == "" && (state.ExpiresAt == nil || time.Now().Before(*state.ExpiresAt)):
		state.State = outboundTestPassed
		return failure("needs_authority", "the approver was unavailable")
	case verdict == "":
		state.State = outboundExpired
		return failure("needs_authority", "no approval arrived in time")
	case verdict != decisionApprove:
		state.State = outboundDenied
		return failure("needs_authority", "the approver denied the record")
	}
	realKey := "real-" + effect
	noteID, err := o.openNote(ctx, name, outboundNote{EffectID: effect, OperationKey: realKey, Record: record, RecordHash: state.RecordHash, Target: *target, Process: identity, Test: test, ApprovalID: request.ApprovalID, DecidedAt: time.Now(), Evidence: evidence})
	state.NoteID, state.OperationKey = noteID, realKey
	if err == nil {
		err = s.stopCause(ctx)
	}
	if err != nil {
		state.State = outboundBlocked
		if noteID > 0 {
			s.repair = map[string]any{"repairIds": []int64{noteID}, "phase": "outbound_note"}
		}
		return err
	}
	state.State = outboundSending
	e.caller.reportOutbound(*state)
	receipt, sent = o.realSender.send(context.WithoutCancel(ctx), realKey, record)
	if !sent {
		state.State = outboundUnknown
		return failure("outbound_unknown", "the real receiver did not acknowledge the record; it must be checked by hand")
	}
	state.State, state.ReceiptID = outboundSent, receipt
	if err := o.closeNote(ctx, noteID); err != nil {
		s.repair = map[string]any{"repairIds": []int64{noteID}, "phase": "outbound_note_sent"}
		slog.WarnContext(ctx, "outbound note not marked sent", "noteId", noteID, "error", err)
	}
	return nil
}
