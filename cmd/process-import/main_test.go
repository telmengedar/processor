package main

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestPrintEchoesTheStdinBlueprintWithoutGraphConfiguration(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"python", "workflow-exception", "operator-grounded"} {
		raw, err := os.ReadFile("../../internal/process/testdata/blueprints/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var output, diagnostic bytes.Buffer
		if exit := run([]string{"-print"}, bytes.NewReader(raw), &output, &diagnostic); exit != 0 {
			t.Fatal(name, diagnostic.String())
		}
		var sent, printed any
		if json.Unmarshal(raw, &sent) != nil || json.Unmarshal(output.Bytes(), &printed) != nil || !reflect.DeepEqual(sent, printed) {
			t.Fatalf("%s: printed blueprint differs from the one on stdin:\n%s", name, output.String())
		}
	}
}

func TestRunRefusesTheRemovedExampleFlags(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"-example", "python", "-print"}, {"-persona-type", "knowledge", "-print"}} {
		var output, diagnostic bytes.Buffer
		if exit := run(args, strings.NewReader(`{"name":"x"}`), &output, &diagnostic); exit != 2 || output.Len() != 0 || !strings.Contains(diagnostic.String(), "flag provided but not defined") {
			t.Fatalf("%v answered %d with %q", args, exit, output.String())
		}
	}
}

func TestRunRefusesStdinThatIsNotExactlyOneBlueprint(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"", "{", `{"name":"x","unknown":1}`, `{"name":"x"} {"name":"y"}`} {
		var output, diagnostic bytes.Buffer
		if exit := run([]string{"-print"}, strings.NewReader(input), &output, &diagnostic); exit != 2 || output.Len() != 0 || diagnostic.String() != "invalid blueprint JSON\n" {
			t.Fatalf("%q answered %d with %q and %q", input, exit, output.String(), diagnostic.String())
		}
	}
}

func TestRunRefusesStdinTwiceTheDefinitionLimitAndPrintsOneThatFits(t *testing.T) {
	t.Parallel()
	blueprint := func(size int) string {
		return `{"name":"` + strings.Repeat("n", size-len(`{"name":""}`)) + `"}`
	}
	var output, diagnostic bytes.Buffer
	if exit := run([]string{"-print"}, strings.NewReader(blueprint(process.MaxDefinitionBytes)), &output, &diagnostic); exit != 0 || output.Len() == 0 {
		t.Fatalf("a blueprint of exactly the limit answered %d with %q", exit, diagnostic.String())
	}
	output.Reset()
	diagnostic.Reset()
	if exit := run([]string{"-print"}, strings.NewReader(blueprint(2*process.MaxDefinitionBytes)), &output, &diagnostic); exit != 2 || output.Len() != 0 || diagnostic.String() != "invalid blueprint JSON\n" {
		t.Fatalf("a blueprint twice the limit answered %d with %q and %d printed bytes", exit, diagnostic.String(), output.Len())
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
