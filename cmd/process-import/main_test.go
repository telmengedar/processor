package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestPrintAuthoredExamplesDoesNotRequireGraphConfiguration(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"gangolf-chat", "python", "workflow-retry", "workflow-exception", "task-operator", "task-generator"} {
		var output, diagnostic bytes.Buffer
		if exit := run([]string{"-example", name, "-persona-type", "knowledge", "-print"}, strings.NewReader(""), &output, &diagnostic); exit != 0 {
			t.Fatal(diagnostic.String())
		}
		var b process.Blueprint
		if json.Unmarshal(output.Bytes(), &b) != nil || len(b.Nodes) < 3 || len(b.Edges) == 0 {
			t.Fatal("blueprint not usable")
		}
		if name == "gangolf-chat" && b.Inputs["persona"].NodeType != "knowledge" {
			t.Fatal("persona node type changed")
		}
	}
}

func TestExistingMemberFlagsRejectIncompleteMetadataOffline(t *testing.T) {
	for _, args := range [][]string{
		{"-bind-member", "memory"},
		{"-bind-id", "99"},
		{"-bind-sha256", strings.Repeat("a", 64)},
		{"-bind-member", "bad symbol", "-bind-id", "99", "-bind-sha256", strings.Repeat("a", 64)},
		{"-bind-member", "memory", "-bind-id", "99", "-bind-sha256", strings.Repeat("z", 64)},
		{"-bind-member", "memory", "-bind-id", "99", "-bind-sha256", strings.Repeat("a", 64), "-print"},
	} {
		var output, diagnostic bytes.Buffer
		if run(args, strings.NewReader("PRIVATE_INPUT_MUST_NOT_BE_READ"), &output, &diagnostic) != 2 || output.Len() != 0 || diagnostic.String() != "invalid existing member binding\n" {
			t.Fatal("invalid publication metadata reached configuration or graph", diagnostic.String())
		}
	}
}
