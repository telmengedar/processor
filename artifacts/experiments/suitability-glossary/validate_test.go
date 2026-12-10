package glossary_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestSuccessorLoadsWithExistingNativeBlueprint(t *testing.T) {
	raw, err := os.ReadFile("candidate.json")
	if err != nil {
		t.Fatal(err)
	}
	var blueprint process.Blueprint
	if err = json.Unmarshal(raw, &blueprint); err != nil {
		t.Fatal(err)
	}
	if err = process.Validate(context.Background(), blueprint); err != nil {
		t.Fatal(err)
	}
}
