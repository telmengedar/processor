package process

import (
	"encoding/json"
	"errors"
)

var errDisclosureRefused = errors.New("disclosed output refused")

// Disclosure returns the compact JSON of the output marked disclose, false when none is marked, or an error when the value may not leave.
func Disclosure(outputs map[string]Declaration, output map[string]any) (json.RawMessage, bool, error) {
	for key, decl := range outputs {
		if !decl.Disclose {
			continue
		}
		raw, err := json.Marshal(output[key])
		if err != nil || len(raw) > 16<<10 {
			return nil, true, errDisclosureRefused
		}
		return raw, true, nil
	}
	return nil, false, nil
}
