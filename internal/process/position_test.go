package process_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func placedRetry() process.Blueprint {
	b := process.WorkflowRetryExample()
	b.Nodes = append([]process.DraftNode(nil), b.Nodes...)
	b.Nodes[0].Position = &process.Position{X: 12.5, Y: -40}
	b.Nodes[2].Position = &process.Position{X: 700, Y: 0.25}
	return b
}

func TestImportIgnoresPositionsAndPublishesExactlyWhatItPublishesWithoutThem(t *testing.T) {
	t.Parallel()
	plain, placed := newGraph(), newGraph()
	if _, err := process.Import(context.Background(), plain, process.WorkflowRetryExample()); err != nil {
		t.Fatal(err)
	}
	publication, err := process.Import(context.Background(), placed, placedRetry())
	if err != nil {
		t.Fatal(err)
	}
	if len(plain.publications) == 0 || len(placed.publications) != len(plain.publications) || len(placed.edges) != len(plain.edges) {
		t.Fatalf("publications %d and %d, edges %d and %d", len(plain.publications), len(placed.publications), len(plain.edges), len(placed.edges))
	}
	if _, err := process.Load(context.Background(), placed, process.Request{ProcessID: publication.ProcessID}); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAcceptsABlueprintThatCarriesPositions(t *testing.T) {
	t.Parallel()
	if err := process.Validate(context.Background(), placedRetry()); err != nil {
		t.Fatal(err)
	}
}

func TestABlueprintNodeReadsAPositionFromItsXAndYKeys(t *testing.T) {
	t.Parallel()
	var node process.DraftNode
	if err := json.Unmarshal([]byte(`{"symbol":"s","type":"process-step","name":"n","body":{},"position":{"x":31.5,"y":-8.25}}`), &node); err != nil {
		t.Fatal(err)
	}
	if node.Position == nil || *node.Position != (process.Position{X: 31.5, Y: -8.25}) {
		t.Fatalf("decoded %+v", node.Position)
	}
	plain, err := json.Marshal(process.DraftNode{Symbol: "s"})
	if err != nil || strings.Contains(string(plain), "position") {
		t.Fatalf("an unplaced node encodes %s %v", plain, err)
	}
}

func TestAPositionThatLacksAnXOrAYOrNamesAnythingElseIsNotDecoded(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"empty object":    `{}`,
		"only an x":       `{"x":5}`,
		"only a y":        `{"y":5}`,
		"null x":          `{"x":null,"y":1}`,
		"unknown key":     `{"x":1,"y":1,"z":1}`,
		"not an object":   `[1,2]`,
		"text coordinate": `{"x":"1","y":1}`,
	} {
		var node process.DraftNode
		if err := json.Unmarshal([]byte(`{"symbol":"s","position":`+text+`}`), &node); err == nil {
			t.Errorf("%s decoded as %+v", name, node.Position)
		}
	}
}

func TestAPositionOfNullIsUnplacedAndAPositionAtZeroZeroIsPlaced(t *testing.T) {
	t.Parallel()
	var unplaced, placed process.DraftNode
	if err := json.Unmarshal([]byte(`{"symbol":"s","position":null}`), &unplaced); err != nil || unplaced.Position != nil {
		t.Fatalf("null decoded as %+v %v", unplaced.Position, err)
	}
	if err := json.Unmarshal([]byte(`{"symbol":"s","position":{"x":0,"y":0}}`), &placed); err != nil || placed.Position == nil || *placed.Position != (process.Position{}) {
		t.Fatalf("0,0 decoded as %+v %v", placed.Position, err)
	}
}
