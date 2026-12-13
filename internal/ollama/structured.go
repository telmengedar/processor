package ollama

import (
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/strictjson"
	"net/url"
	"strings"
)

func cloudOrigin(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && strings.EqualFold(parsed.Hostname(), "ollama.com")
}

func structuredContent(raw []byte) (json.RawMessage, error) {
	if strictjson.Check(string(raw)) != nil {
		return nil, completion.ErrInvalidStructuredResponse
	}
	fields, err := structuredFields(raw, "done", "error", "done_reason", "remote_host", "message")
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"error", "done_reason", "remote_host"} {
		if value, present := fields[name]; present && (len(value) == 0 || value[0] != '"') {
			return nil, completion.ErrInvalidStructuredResponse
		}
	}
	var envelope struct {
		Done       bool   `json:"done"`
		Error      string `json:"error"`
		DoneReason string `json:"done_reason"`
		RemoteHost string `json:"remote_host"`
		Message    struct {
			Role    string            `json:"role"`
			Content *string           `json:"content"`
			Calls   []json.RawMessage `json:"tool_calls"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, completion.ErrInvalidStructuredResponse
	}
	if cloudOrigin(envelope.RemoteHost) {
		return nil, completion.ErrUnsupportedResponseSchema
	}
	if envelope.Error != "" {
		return nil, fmt.Errorf("schema completion provider error")
	}
	message, err := structuredFields(fields["message"], "role", "content", "tool_calls")
	if err != nil {
		return nil, err
	}
	if value, present := message["tool_calls"]; present && (len(value) == 0 || value[0] != '[') {
		return nil, completion.ErrInvalidStructuredResponse
	}
	if !envelope.Done || envelope.DoneReason == "length" || envelope.Message.Role != "assistant" || envelope.Message.Content == nil || len(envelope.Message.Calls) != 0 {
		return nil, completion.ErrInvalidStructuredResponse
	}
	return json.RawMessage(*envelope.Message.Content), nil
}

func structuredFields(raw []byte, controls ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, completion.ErrInvalidStructuredResponse
	}
	for field := range fields {
		for _, control := range controls {
			if field != control && strings.EqualFold(field, control) {
				return nil, completion.ErrInvalidStructuredResponse
			}
		}
	}
	return fields, nil
}
