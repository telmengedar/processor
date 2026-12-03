package completion

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type ModelID string

var ErrInvalidModel = errors.New("selected model is unavailable or unsupported")

func (m ModelID) Validate() error {
	if m == "" || !utf8.ValidString(string(m)) || strings.TrimSpace(string(m)) != string(m) || strings.ContainsFunc(string(m), unicode.IsControl) {
		return fmt.Errorf("model must be an exact nonblank identifier without whitespace padding or control characters")
	}
	return nil
}

func (m *ModelID) UnmarshalJSON(raw []byte) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("model must be a string")
	}
	parsed := ModelID(text)
	if err := parsed.Validate(); err != nil {
		return err
	}
	*m = parsed
	return nil
}
