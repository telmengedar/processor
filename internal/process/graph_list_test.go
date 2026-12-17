package process_test

import (
	"context"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func graphListBlueprint() process.Blueprint {
	b := graphApplyBlueprint()
	b.Name = "Graph listing"
	body := b.Nodes[1].Body.(map[string]any)
	delete(body, "graphWrite")
	body["builtin"] = "graphList"
	body["name"] = "graphList"
	body["graphRead"] = map[string]any{"root": symbolic("root"), "maxNodes": 1000}
	return b
}

func TestGraphListAdmissionCompatibility(t *testing.T) {
	for _, mode := range []string{"valid", "missing", "root", "max", "other", "write", "judgement"} {
		t.Run(mode, func(t *testing.T) {
			b := graphListBlueprint()
			body := b.Nodes[1].Body.(map[string]any)
			scope := body["graphRead"].(map[string]any)
			switch mode {
			case "missing":
				delete(body, "graphRead")
			case "root":
				scope["root"] = 999
			case "max":
				scope["maxNodes"] = 0
			case "other":
				body["builtin"] = "select"
			case "write":
				body["graphWrite"] = map[string]any{"root": symbolic("root"), "types": []string{"fact"}}
			case "judgement":
				step := b.Nodes[2].Body.(process.Step)
				step.Kind = "judgement"
				b.Nodes[2].Body = step
			}
			err := process.Validate(context.Background(), b)
			if (err == nil) != (mode == "valid") {
				t.Fatalf("%s: %v", mode, err)
			}
		})
	}
}
