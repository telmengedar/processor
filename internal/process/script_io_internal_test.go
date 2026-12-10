package process

import (
	"math"
	"strings"
	"testing"
)

func TestScriptInputAndEncodingHaveNoByteBound(t *testing.T) {
	t.Parallel()
	large := map[string]any{"large": strings.Repeat("x", 4*MaxContextBytes)}
	if local, err := scriptInput(large); err != nil || len(local["large"].(string)) != 4*MaxContextBytes {
		t.Fatalf("a script input above 32 KiB was refused: %v", err)
	}
	if body, err := boundedJSON(large); err != nil || len(body) <= MaxContextBytes {
		t.Fatalf("a script value above 32 KiB was refused: %d %v", len(body), err)
	}
	if _, err := boundedJSON(math.NaN()); err == nil {
		t.Fatal("a value with no JSON encoding was accepted")
	}
}
