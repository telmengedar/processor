package process

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"
)

const (
	outboundSendBound    = 10 * time.Second
	outboundAckBound     = 2048
	outboundReceiptBound = 128
	outboundAckStatus    = "appended"
)

type outboundSender struct {
	url    string
	token  string
	client *http.Client
}

func newOutboundSender(url, token string) *outboundSender {
	return &outboundSender{url: url, token: token, client: newOutboundClient()}
}

func newOutboundClient() *http.Client {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true, Protocols: protocols},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (s *outboundSender) send(ctx context.Context, operationKey string, record []byte) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, outboundSendBound)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(record))
	if err != nil {
		return "", false
	}
	request.GetBody = nil
	recordHash := Hash(string(record))
	request.Header.Set("Authorization", "Bearer "+s.token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Processor-Operation-Key", operationKey)
	request.Header.Set("Processor-Record-Sha256", recordHash)
	response, err := s.client.Do(request)
	if err != nil {
		return "", false
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, outboundAckBound+1))
	var ack map[string]any
	if err != nil || response.StatusCode != http.StatusCreated || len(body) > outboundAckBound || decode(string(body), &ack) != nil {
		return "", false
	}
	receipt, ok := ack["receiptId"].(string)
	if !ok || receipt == "" || len(receipt) > outboundReceiptBound || len(ack) != 4 || ack["operationKey"] != operationKey || ack["recordHash"] != recordHash || ack["status"] != outboundAckStatus {
		return "", false
	}
	return receipt, true
}
