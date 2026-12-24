package process

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"
)

const (
	teamsAdapterRevision = "processor-teams-v1"
	teamsReadInterval    = 2 * time.Second
	teamsAnswerBound     = 64 << 10
	teamsIdentifierBound = 128
)

// OutboundTeams is the administrator-pinned Teams approval bridge of an outbound profile.
type OutboundTeams struct {
	URL                     string `json:"url"`
	ApproverBindingID       string `json:"approverBindingId"`
	ApproverBindingRevision string `json:"approverBindingRevision"`
}

type teamsApprover struct {
	bridge OutboundTeams
	realm  string
	token  string
	client *http.Client
}

func newTeamsApprover(bridge OutboundTeams, realm, token string) *teamsApprover {
	return &teamsApprover{bridge: bridge, realm: realm, token: token, client: newOutboundClient()}
}

func admissibleBridge(bridge OutboundTeams, realm string) bool {
	for _, identifier := range []string{realm, bridge.ApproverBindingID, bridge.ApproverBindingRevision} {
		if strings.TrimSpace(identifier) == "" || len(identifier) > teamsIdentifierBound {
			return false
		}
	}
	return admissibleAddress(bridge.URL)
}

func (a *teamsApprover) registration(request ApprovalRequest) []byte {
	receipt, _ := json.Marshal(map[string]string{"operationKey": request.Test.Receipt.OperationKey, "recordHash": request.Test.Receipt.RecordHash, "receiptId": request.Test.Receipt.ReceiptID, "status": request.Test.Receipt.Status})
	body, _ := json.Marshal(map[string]any{
		"version":                 1,
		"approvalId":              request.ApprovalID,
		"effectId":                request.EffectID,
		"realmId":                 a.realm,
		"taskId":                  request.TaskID,
		"requestHash":             request.RequestHash,
		"presentationHash":        request.RequestHash,
		"intentHash":              request.RequestHash,
		"codeHash":                request.Process.Hash,
		"profileHash":             request.ProfileHash,
		"adapterRevision":         teamsAdapterRevision,
		"targetBindingHash":       hashJSON(request.Real),
		"testBindingHash":         hashJSON(request.Test.OutboundTarget),
		"realTarget":              map[string]string{"method": http.MethodPost, "url": request.Real.URL, "purpose": request.Real.Purpose},
		"testTarget":              map[string]string{"method": http.MethodPost, "url": request.Test.URL, "isolationLabel": request.Test.Isolation},
		"recordJson":              string(request.Record),
		"recordHash":              request.RecordHash,
		"test":                    map[string]any{"operationKey": request.Test.Receipt.OperationKey, "httpStatus": http.StatusCreated, "result": "passed", "receiptJson": string(receipt), "receiptHash": Hash(string(receipt)), "completedAt": request.Test.Receipt.CompletedAt.Unix()},
		"approverBindingId":       a.bridge.ApproverBindingID,
		"approverBindingRevision": a.bridge.ApproverBindingRevision,
		"expiresAt":               request.ExpiresAt.Unix(),
	})
	return body
}

func (a *teamsApprover) decide(ctx context.Context, request ApprovalRequest, open func()) (string, json.RawMessage) {
	body := a.registration(request)
	var sent map[string]any
	_ = decode(string(body), &sent)
	resource := strings.TrimSuffix(a.bridge.URL, "/") + "/i1/teams/approval-requests"
	view, status := a.call(ctx, http.MethodPost, resource, body)
	if status == 0 || status >= http.StatusInternalServerError {
		view, status = a.call(ctx, http.MethodPost, resource, body)
	}
	registered, _ := view["registrationHash"].(string)
	if registered == "" {
		slog.WarnContext(ctx, "approval registration failed", "approvalId", request.ApprovalID, "status", status)
		return "", nil
	}
	open()
	ticker := time.NewTicker(teamsReadInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", nil
		case <-ticker.C:
		}
		view, _ = a.call(ctx, http.MethodGet, resource+"/"+request.ApprovalID, nil)
		if view["decision"] != nil {
			break
		}
	}
	send, _ := view["send"].(map[string]any)
	eligibility, _ := view["eligibility"].(map[string]any)
	decision, _ := view["decision"].(map[string]any)
	if reflect.DeepEqual(view["registration"], sent) && view["registrationHash"] == registered && send["state"] == "sent" && eligibility["valid"] == true {
		evidence, _ := json.Marshal(map[string]any{"registrationHash": registered, "decision": decision})
		switch decision["answer"] {
		case "yes":
			return decisionApprove, evidence
		case "no":
			return decisionDeny, evidence
		}
	}
	slog.WarnContext(ctx, "approval decision not accepted", "approvalId", request.ApprovalID)
	return "", nil
}

func (a *teamsApprover) call(ctx context.Context, method, address string, body []byte) (map[string]any, int) {
	ctx, cancel := context.WithTimeout(ctx, outboundSendBound)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return nil, 0
	}
	request.Header.Set("Authorization", "Bearer "+a.token)
	request.Header.Set("Content-Type", "application/json")
	response, err := a.client.Do(request)
	if err != nil {
		return nil, 0
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, teamsAnswerBound+1))
	if err != nil {
		return nil, 0
	}
	var view map[string]any
	if response.StatusCode != http.StatusOK || len(answer) > teamsAnswerBound || decode(string(answer), &view) != nil {
		return nil, response.StatusCode
	}
	return view, response.StatusCode
}
