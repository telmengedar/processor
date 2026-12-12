package boot

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/telmengedar/processor/internal/completion"
)

const envOllamaContextTokens = "PROCESSOR_OLLAMA_CONTEXT_TOKENS"

func loadOllamaContextTokens(lookup lookupFunc) (map[string]int, error) {
	raw, present := lookup(envOllamaContextTokens)
	if !present {
		return nil, nil
	}
	invalid := func() (map[string]int, error) {
		return nil, fmt.Errorf("%s must be a JSON object mapping unique exact model IDs to positive integer context token counts", envOllamaContextTokens)
	}
	if !utf8.ValidString(raw) {
		return invalid()
	}
	d := json.NewDecoder(strings.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return invalid()
	}
	counts := map[string]int{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return invalid()
		}
		id, ok := key.(string)
		if !ok || completion.ModelID(id).Validate() != nil {
			return invalid()
		}
		if _, duplicate := counts[id]; duplicate {
			return invalid()
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return invalid()
		}
		n, err := strconv.Atoi(string(value))
		if err != nil || n <= 0 {
			return invalid()
		}
		counts[id] = n
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return invalid()
	}
	if _, err := d.Token(); err != io.EOF {
		return invalid()
	}
	return counts, nil
}
