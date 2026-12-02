package completion

import (
	"encoding/json"
	"testing"
)

func TestThinkingSelectorJSON(t *testing.T) {
	type authored struct {
		Thinking Thinking `json:"thinking,omitzero"`
	}
	for _, raw := range []string{`{}`, `{"thinking":false}`, `{"thinking":true}`, `{"thinking":"medium"}`, `{"thinking":"false"}`, `{"thinking":"budgeted"}`} {
		var value authored
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(value)
		if err != nil || string(out) != raw {
			t.Fatalf("roundtrip %s -> %s: %v", raw, out, err)
		}
	}
	for _, raw := range []string{`null`, `0`, `[]`, `{}`, `""`, `" "`, `" medium"`, `"medium\n"`} {
		var value Thinking
		if err := json.Unmarshal([]byte(raw), &value); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, value := range []Thinking{NamedThinking(""), NamedThinking(" high ")} {
		if value.Validate() == nil {
			t.Errorf("accepted constructed invalid selector")
		}
	}
}
