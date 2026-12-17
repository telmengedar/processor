package main

import (
	"bytes"
	"encoding/json"
	"io"
)

func uniqueJSON(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 100 {
			return false
		}
		token, err := d.Token()
		if err != nil {
			return false
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return true
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				name, ok := key.(string)
				if err != nil || !ok || seen[name] {
					return false
				}
				seen[name] = true
				if !value(depth + 1) {
					return false
				}
			}
			end, err := d.Token()
			return err == nil && end == json.Delim('}')
		case '[':
			for d.More() {
				if !value(depth + 1) {
					return false
				}
			}
			end, err := d.Token()
			return err == nil && end == json.Delim(']')
		}
		return false
	}
	return value(0) && func() bool { _, err := d.Token(); return err == io.EOF }()
}
func exactPhaseKeys(raw []byte, phase string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	allowed := []string{"version", "customerId"}
	if phase == "before-ingest" {
		allowed = []string{"version", "snapshot"}
	}
	if phase == "guidance" {
		allowed = []string{"version", "question", "guidance"}
	}
	if len(fields) != len(allowed) {
		return false
	}
	for _, name := range allowed {
		if len(fields[name]) == 0 || string(fields[name]) == "null" {
			return false
		}
	}
	return true
}
