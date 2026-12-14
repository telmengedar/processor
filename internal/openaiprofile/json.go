package openaiprofile

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

var errInvalidJSON = errors.New("invalid OpenAI profile JSON")

func ValidateJSON(raw []byte, response bool) error {
	if !utf8.Valid(raw) {
		return errInvalidJSON
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := envelopeKeys(d, 0, response); err != nil {
		return errInvalidJSON
	}
	if _, err := d.Token(); err != io.EOF {
		return errInvalidJSON
	}
	return nil
}

func envelopeKeys(d *json.Decoder, depth int, response bool) error {
	if depth > 64 {
		return errInvalidJSON
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	opening, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch opening {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			token, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return errInvalidJSON
			}
			normalized := key
			if response {
				normalized = strings.ToLower(key)
				for _, known := range []string{"error", "code", "choices", "message", "content", "reasoning", "tool_calls", "finish_reason", "usage", "prompt_tokens", "completion_tokens", "model", "id", "type", "function", "name", "arguments"} {
					if strings.EqualFold(key, known) && key != known {
						return errInvalidJSON
					}
				}
			}
			if seen[normalized] {
				return errInvalidJSON
			}
			seen[normalized] = true
			if err := envelopeKeys(d, depth+1, response); err != nil {
				return err
			}
		}
	case '[':
		for d.More() {
			if err := envelopeKeys(d, depth+1, response); err != nil {
				return err
			}
		}
	default:
		return errInvalidJSON
	}
	_, err = d.Token()
	return err
}
