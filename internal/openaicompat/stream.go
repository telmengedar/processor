package openaicompat

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	eventStreamType = "text/event-stream"
	dataPrefix      = "data:"
	streamEnd       = "[DONE]"
)

var (
	errNotUTF8    = errors.New("structured response is not UTF-8")
	errIncomplete = errors.New("the response ended before its final event")
	errTooLarge   = errors.New("the response exceeds its size bound")
)

type streamChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta        streamDelta `json:"delta"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type streamDelta struct {
	Content   *string          `json:"content"`
	Reasoning string           `json:"reasoning"`
	ToolCalls []streamToolCall `json:"tool_calls"`
}

type streamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func decodeCompletion(resp *http.Response, strictUTF8 bool, limit int) (chatResponse, error) {
	if strings.HasPrefix(resp.Header.Get("Content-Type"), eventStreamType) {
		return decodeEvents(resp.Body, strictUTF8, limit)
	}
	return decodeWhole(resp.Body, strictUTF8, limit)
}

func decodeWhole(r io.Reader, strictUTF8 bool, limit int) (chatResponse, error) {
	if limit > 0 {
		r = io.LimitReader(r, int64(limit)+1)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return chatResponse{}, err
	}
	if limit > 0 && len(raw) > limit {
		return chatResponse{}, errTooLarge
	}
	if strictUTF8 && !utf8.Valid(raw) {
		return chatResponse{}, errNotUTF8
	}
	var wire chatResponse
	if err := json.Unmarshal(raw, &wire); err != nil {
		return chatResponse{}, err
	}
	return wire, nil
}

func decodeEvents(r io.Reader, strictUTF8 bool, limit int) (chatResponse, error) {
	reader := bufio.NewReader(r)
	var whole chatResponse
	calls := map[int]int{}
	ended := false
	for !ended {
		line, readErr := reader.ReadBytes('\n')
		if payload, isData := bytes.CutPrefix(bytes.TrimSpace(line), []byte(dataPrefix)); isData {
			payload = bytes.TrimSpace(payload)
			if string(payload) == streamEnd {
				ended = true
			} else if err := whole.mergeEvent(payload, strictUTF8, calls); err != nil {
				return chatResponse{}, err
			}
			if limit > 0 && whole.size() > limit {
				return chatResponse{}, errTooLarge
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return chatResponse{}, readErr
		}
	}
	if !ended && (len(whole.Choices) == 0 || whole.Choices[0].FinishReason == "") {
		return chatResponse{}, errIncomplete
	}
	return whole, nil
}

func (r *chatResponse) mergeEvent(payload []byte, strictUTF8 bool, calls map[int]int) error {
	if strictUTF8 && !utf8.Valid(payload) {
		return errNotUTF8
	}
	var chunk streamChunk
	if err := json.Unmarshal(payload, &chunk); err != nil {
		return err
	}
	if chunk.Error != nil {
		return fmt.Errorf("the endpoint reported: %s", chunk.Error.Message)
	}
	r.Model = cmp.Or(chunk.Model, r.Model)
	if chunk.Usage != nil {
		r.Usage = chunk.Usage
	}
	if len(chunk.Choices) == 0 {
		return nil
	}
	if len(r.Choices) == 0 {
		r.Choices = []wireChoice{{}}
	}
	choice := &r.Choices[0]
	delta := chunk.Choices[0].Delta
	if delta.Content != nil {
		if choice.Message.Content == nil {
			choice.Message.Content = new(string)
		}
		*choice.Message.Content += *delta.Content
	}
	choice.Message.Reasoning += delta.Reasoning
	choice.FinishReason = cmp.Or(chunk.Choices[0].FinishReason, choice.FinishReason)
	for _, fragment := range delta.ToolCalls {
		position, seen := calls[fragment.Index]
		if !seen {
			position = len(choice.Message.ToolCalls)
			calls[fragment.Index] = position
			choice.Message.ToolCalls = append(choice.Message.ToolCalls, wireToolCall{})
		}
		call := &choice.Message.ToolCalls[position]
		call.ID = cmp.Or(fragment.ID, call.ID)
		call.Type = cmp.Or(fragment.Type, call.Type)
		call.Function.Name = cmp.Or(fragment.Function.Name, call.Function.Name)
		call.Function.Arguments += fragment.Function.Arguments
	}
	return nil
}

func (r chatResponse) size() int {
	size := 0
	for _, choice := range r.Choices {
		if choice.Message.Content != nil {
			size += len(*choice.Message.Content)
		}
		size += len(choice.Message.Reasoning)
		for _, call := range choice.Message.ToolCalls {
			size += len(call.Function.Name) + len(call.Function.Arguments)
		}
	}
	return size
}
