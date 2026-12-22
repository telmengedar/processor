package process

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

func blueprintFixtures() map[string]Blueprint {
	thinking := completion.NamedThinking("medium")
	return map[string]Blueprint{
		"select":             SelectExample(),
		"workflow-retry":     WorkflowRetryExample(),
		"workflow-exception": WorkflowExceptionExample(),
		"operator":           OperatorBlueprint(thinking),
		"operator-ask":       OperatorBlueprintV3(thinking),
		"operator-grounded":  OperatorBlueprintGrounded(thinking),
		"generator":          GeneratorBlueprint(thinking),
		"generator-ask":      GeneratorBlueprintV3(thinking),
		"tool-generator-ask": ToolGeneratorBlueprintV3(thinking),
	}
}

func TestBlueprintFixtureFilesEqualTheirInPackageBuilders(t *testing.T) {
	t.Parallel()
	for name, blueprint := range blueprintFixtures() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			want, err := json.MarshalIndent(blueprint, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile("testdata/blueprints/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, append(want, '\n')) {
				t.Fatalf("testdata/blueprints/%s.json differs from its builder", name)
			}
		})
	}
}
