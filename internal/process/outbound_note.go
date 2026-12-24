package process

import (
	"context"
	"encoding/json"
	"time"
)

const (
	outboundNoteType    = "outbound-note"
	outboundNoteSending = "sending"
	outboundNoteSent    = "sent"
)

type outboundNote struct {
	EffectID     string              `json:"effectId"`
	OperationKey string              `json:"operationKey"`
	Record       json.RawMessage     `json:"record"`
	RecordHash   string              `json:"recordHash"`
	Target       OutboundRealTarget  `json:"target"`
	Process      Identity            `json:"process"`
	Test         OutboundTestReceipt `json:"testReceipt"`
	ApprovalID   string              `json:"approvalId"`
	DecidedAt    time.Time           `json:"decidedAt"`
	Evidence     json.RawMessage     `json:"channelEvidence,omitempty"`
}

func outboundNoteName(address string, record []byte) string {
	return "Outbound note " + Hash(canonicalAddress(address)+"\n"+string(record))
}

func (o *Operator) openNotes(ctx context.Context, name string) ([]RegistryNode, error) {
	return o.Store.NamedRecords(ctx, outboundNoteType, name, o.Profile.ControlRoot, outboundNoteSending)
}

func (o *Operator) openNote(ctx context.Context, name string, note outboundNote) (int64, *Error) {
	id, err := o.writeRecord(ctx, outboundNoteType, name, o.Profile.ControlRoot, note, []int64{o.Profile.ControlRoot})
	if err == nil {
		err = o.Store.SetTaskStatus(ctx, id, outboundNoteSending)
	}
	var open []RegistryNode
	if err == nil {
		open, err = o.openNotes(ctx, name)
	}
	if err != nil {
		return id, failure("registry_unavailable", "the outbound note was not confirmed")
	}
	if len(open) != 1 || open[0].ID != id {
		return id, failure("outbound_blocked", "the outbound note is not the only unresolved one")
	}
	return id, nil
}

func (o *Operator) closeNote(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), receiptWriteBound)
	defer cancel()
	if err := o.Store.SetTaskStatus(ctx, id, outboundNoteSent); err != nil {
		return err
	}
	n, err := o.privateNode(ctx, id, o.Profile.ControlRoot, outboundNoteType)
	if err != nil || n.Status != outboundNoteSent {
		return failure("registry_unavailable", "note status readback failed")
	}
	return nil
}
