package workflow_test

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func blueprintFixture(t testing.TB, name string) process.Blueprint {
	t.Helper()
	raw, err := os.ReadFile("../process/testdata/blueprints/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	var b process.Blueprint
	if err := decoder.Decode(&b); err != nil {
		t.Fatal(err)
	}
	return b
}

func gangolfChatV2(t testing.TB) process.Blueprint {
	t.Helper()
	b := blueprintFixture(t, "gangolf-v2")
	b.Inputs["persona"] = process.Declaration{Type: "nodeRef", NodeType: "knowledge"}
	for i, node := range b.Nodes {
		if node.Type == "process-prompt-template" {
			template, err := os.ReadFile("../process/testdata/blueprints/" + node.Body.(string))
			if err != nil {
				t.Fatal(err)
			}
			b.Nodes[i].Body = string(template)
		}
	}
	return b
}
