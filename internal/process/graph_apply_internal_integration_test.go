//go:build integration

package process

import (
	"context"
	"strings"
	"testing"
)

func TestGraphApplyGeneratedPublicationNeedsAuthority(t *testing.T) {
	operator, store, _ := operatorFixture(t, nil)
	b := generatedFixtureBlueprint()
	before := store.creates
	writer := Tool{Version: 2, Name: "writer", Description: "write", Builtin: "graphApply", Schema: unrestrictedObject()}
	operator.Profile.Catalogue = append(operator.Profile.Catalogue, writer)
	body := map[string]any{"version": 2, "name": "writer", "description": "write", "builtin": "graphApply", "schema": unrestrictedObject(), "graphWrite": map[string]any{"root": int64(2), "types": []string{"fact"}}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "writer", Type: "process-tool", Name: "writer", Body: body})
	if err := Validate(context.Background(), b); err != nil {
		t.Fatalf("authored fixture invalid independently of authority: %v", err)
	}
	_, _, err := operator.admit(context.Background(), b)
	if err == nil || !strings.Contains(err.Error(), "authority") || store.creates != before {
		t.Fatalf("%v creates=%d", err, store.creates-before)
	}
}
