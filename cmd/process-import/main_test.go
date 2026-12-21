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
	for _, name := range []string{"select", "workflow-exception", "operator-grounded"} {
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

func registrationInput(t *testing.T, source string) string {
	t.Helper()
	raw, err := json.Marshal(process.ToolRegistration{Tool: process.Tool{Version: 2, Name: "unique_sort", Description: "Sort distinct values.", Schema: process.Schema{Type: "object"}}, Source: source})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRegisterToolRefusesOversizedStdinBeforeGraphConfiguration(t *testing.T) {
	t.Setenv("PROCESSOR_DIVOID_URL", "")
	var output, diagnostic bytes.Buffer
	if exit := run([]string{"-register-tool"}, strings.NewReader(registrationInput(t, "def run(args):\n return 1")), &output, &diagnostic); exit != 1 || diagnostic.String() != "Graph configuration unavailable\n" {
		t.Fatalf("a valid registration did not reach the graph configuration: %d %q", exit, diagnostic.String())
	}
	diagnostic.Reset()
	pair := strings.Replace(registrationInput(t, "x"), `"source":"x"`, `"source":"x\ud83d\ude00"`, 1)
	if !strings.Contains(pair, `\ud83d\ude00`) {
		t.Fatal("the valid pair was not built")
	}
	if exit := run([]string{"-register-tool"}, strings.NewReader(pair), &output, &diagnostic); exit != 1 || diagnostic.String() != "Graph configuration unavailable\n" {
		t.Fatalf("a valid surrogate pair was refused: %d %q", exit, diagnostic.String())
	}
	diagnostic.Reset()
	if exit := run([]string{"-register-tool"}, strings.NewReader(registrationInput(t, "#"+strings.Repeat("x", process.MaxDefinitionBytes))), &output, &diagnostic); exit != 2 || output.Len() != 0 || diagnostic.String() != "invalid tool registration\n" {
		t.Fatalf("an oversized registration answered %d with %q", exit, diagnostic.String())
	}
}

func TestRegisterToolRefusesStdinThatIsNotExactlyOneRegistration(t *testing.T) {
	t.Parallel()
	valid := registrationInput(t, "x")
	invalidUTF8 := strings.Replace(valid, `"source":"x"`, "\"source\":\"x\xff\"", 1)
	duplicate := strings.Replace(valid, `"source":"x"`, `"source":"x","source":"y"`, 1)
	if invalidUTF8 == valid || duplicate == valid || !strings.Contains(invalidUTF8, "\xff") {
		t.Fatal("the malformed inputs were not built")
	}
	loneSurrogate := strings.Replace(valid, `"source":"x"`, `"source":"x\ud800"`, 1)
	reversedPair := strings.Replace(valid, `"source":"x"`, `"source":"x\ude00\ud83d"`, 1)
	if !strings.Contains(loneSurrogate, `\ud800`) || !strings.Contains(reversedPair, `\ude00`) {
		t.Fatal("the surrogate inputs were not built")
	}
	for _, input := range []string{"", "{", `{"source":"x","unknown":1}`, valid + registrationInput(t, "y"), invalidUTF8, duplicate, loneSurrogate, reversedPair} {
		var output, diagnostic bytes.Buffer
		if exit := run([]string{"-register-tool"}, strings.NewReader(input), &output, &diagnostic); exit != 2 || output.Len() != 0 || diagnostic.String() != "invalid tool registration\n" {
			t.Fatalf("%q answered %d with %q", input, exit, diagnostic.String())
		}
	}
}

func TestRegistryModesRefuseConflictingFlagsAndReachTheGraphConfiguration(t *testing.T) {
	t.Setenv("PROCESSOR_DIVOID_URL", "")
	for _, args := range [][]string{
		{"-register-tool", "-retire-tool", "5"},
		{"-register-tool", "-print"},
		{"-retire-tool", "-1"},
		{"-retire-tool", "5", "-print"},
		{"-register-tool", "-bind-id", "3"},
	} {
		var output, diagnostic bytes.Buffer
		if exit := run(args, strings.NewReader(registrationInput(t, "x")), &output, &diagnostic); exit != 2 || output.Len() != 0 || diagnostic.String() != "invalid tool registry mode\n" {
			t.Fatalf("%v answered %d with %q", args, exit, diagnostic.String())
		}
	}
	var output, diagnostic bytes.Buffer
	if exit := run([]string{"-retire-tool", "5"}, strings.NewReader("INPUT_MUST_NOT_BE_READ"), &output, &diagnostic); exit != 1 || diagnostic.String() != "Graph configuration unavailable\n" {
		t.Fatalf("retire did not reach the graph configuration: %d %q", exit, diagnostic.String())
	}
	t.Setenv("PROCESSOR_DIVOID_URL", "http://127.0.0.1:1")
	t.Setenv("PROCESSOR_DIVOID_KEY", "fixture-nonsecret")
	t.Setenv("PROCESSOR_OPERATOR_PROFILE", "")
	t.Setenv("PROCESSOR_OPERATOR_TOKEN", "")
	diagnostic.Reset()
	if exit := run([]string{"-retire-tool", "5"}, strings.NewReader(""), &output, &diagnostic); exit != 1 || diagnostic.String() != "operator profile unavailable\n" {
		t.Fatalf("retire ran without an operator profile: %d %q", exit, diagnostic.String())
	}
}
