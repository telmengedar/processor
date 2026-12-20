package ollama

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

var (
	errNotUTF8    = errors.New("structured response is not UTF-8")
	errIncomplete = errors.New("the response ended before its final chunk")
	errTooLarge   = errors.New("the response exceeds its size bound")
)

func decodeChat(r io.Reader, strictUTF8 bool, limit int) (chatResponse, error) {
	decoder := json.NewDecoder(r)
	var whole chatResponse
	for !whole.Done && whole.DoneReason == "" {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			if err == io.EOF {
				return chatResponse{}, errIncomplete
			}
			return chatResponse{}, err
		}
		if strictUTF8 && !utf8.Valid(raw) {
			return chatResponse{}, errNotUTF8
		}
		var chunk chatResponse
		if err := json.Unmarshal(raw, &chunk); err != nil {
			return chatResponse{}, err
		}
		if chunk.Error != "" {
			return chatResponse{}, fmt.Errorf("the endpoint reported: %s", chunk.Error)
		}
		whole.merge(chunk)
		if limit > 0 && whole.size() > limit {
			return chatResponse{}, errTooLarge
		}
	}
	return whole, nil
}

func (r *chatResponse) merge(chunk chatResponse) {
	r.Model = cmp.Or(chunk.Model, r.Model)
	r.Message.Content += chunk.Message.Content
	r.Message.Thinking += chunk.Message.Thinking
	r.Message.ToolCalls = append(r.Message.ToolCalls, chunk.Message.ToolCalls...)
	r.DoneReason = cmp.Or(chunk.DoneReason, r.DoneReason)
	if chunk.PromptEvalCount != nil {
		r.PromptEvalCount = chunk.PromptEvalCount
	}
	if chunk.EvalCount != nil {
		r.EvalCount = chunk.EvalCount
	}
	r.Done = chunk.Done
}

func (r chatResponse) size() int {
	size := len(r.Message.Content) + len(r.Message.Thinking)
	for _, call := range r.Message.ToolCalls {
		size += len(call.Function.Name) + len(call.Function.Arguments)
	}
	return size
}
