package completion

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Thinking is an optional, exact boolean or named provider control. Its zero
// value is omitted authoring and retains the historical false wire request.
// Values are immutable and may safely be carried by concurrent requests.
type Thinking struct {
	kind byte
	on   bool
	name string
}

func BoolThinking(on bool) Thinking      { return Thinking{kind: 'b', on: on} }
func NamedThinking(name string) Thinking { return Thinking{kind: 's', name: name} }
func (t Thinking) IsZero() bool          { return t.kind == 0 }

func (t Thinking) Validate() error {
	if t.kind == 0 || t.kind == 'b' {
		return nil
	}
	if t.kind == 's' && t.name != "" && strings.TrimSpace(t.name) == t.name {
		return nil
	}
	return fmt.Errorf("thinking must be a boolean or exact nonblank name without surrounding whitespace")
}

func (t Thinking) MarshalJSON() ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if t.kind == 's' {
		return json.Marshal(t.name)
	}
	return json.Marshal(t.on)
}

func (t *Thinking) UnmarshalJSON(raw []byte) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	var parsed Thinking
	switch v := value.(type) {
	case bool:
		parsed = BoolThinking(v)
	case string:
		parsed = NamedThinking(v)
	default:
		return fmt.Errorf("thinking must be a boolean or exact nonblank name")
	}
	if err := parsed.Validate(); err != nil {
		return err
	}
	*t = parsed
	return nil
}
