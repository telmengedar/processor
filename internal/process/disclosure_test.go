package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/process"
)

func disclosureBlueprint(version int, inputs, outputs map[string]process.Declaration) process.Blueprint {
	output := map[string]any{}
	for key := range outputs {
		output[key] = map[string]any{"available": true}
	}
	return process.Blueprint{Version: version, Name: "Disclosure", Entry: "done", Inputs: inputs, Outputs: outputs, Nodes: []process.DraftNode{
		{Symbol: "done", Type: "process-step", Name: "done", Body: process.Step{Version: max(version, 1), Key: "done", Kind: "return", Output: output}},
	}}
}

func TestLoadRejectsMisplacedDisclosure(t *testing.T) {
	text := map[string]process.Declaration{"text": {Type: "string"}}
	cases := map[string]struct {
		blueprint process.Blueprint
		key       string
	}{
		"input":      {disclosureBlueprint(2, map[string]process.Declaration{"text": {Type: "object", Disclose: true}}, map[string]process.Declaration{"summary": {Type: "object"}}), "text"},
		"non-object": {disclosureBlueprint(2, text, map[string]process.Declaration{"summary": {Type: "string", Disclose: true}}), "summary"},
		"two":        {disclosureBlueprint(2, text, map[string]process.Declaration{"alpha": {Type: "object", Disclose: true}, "beta": {Type: "object", Disclose: true}}), "beta"},
		"version-1":  {disclosureBlueprint(1, text, map[string]process.Declaration{"summary": {Type: "object", Disclose: true}}), "summary"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var refusal *process.Error
			err := process.Validate(context.Background(), c.blueprint)
			if !errors.As(err, &refusal) || refusal.Code != "invalid_definition" {
				t.Fatalf("misplaced disclosure accepted: %v", err)
			}
			if where, ok := refusal.Location(); !ok || where.Declaration != c.key {
				t.Fatalf("refusal names %+v, want declaration %s", where, c.key)
			}
			for _, decls := range []map[string]process.Declaration{c.blueprint.Inputs, c.blueprint.Outputs} {
				for key, decl := range decls {
					decl.Disclose = false
					decls[key] = decl
				}
			}
			if err := process.Validate(context.Background(), c.blueprint); err != nil {
				t.Fatalf("same definition without the marker refused: %v", err)
			}
		})
	}
	if err := process.Validate(context.Background(), disclosureBlueprint(2, text, map[string]process.Declaration{"summary": {Type: "object", Disclose: true}, "reply": {Type: "object"}})); err != nil {
		t.Fatalf("single v2 object disclosure refused: %v", err)
	}
}

func TestDeclarationsWithoutDisclosureSerializeUnchanged(t *testing.T) {
	thinking := completion.NamedThinking("medium")
	for name, c := range map[string]struct {
		decls map[string]process.Declaration
		want  string
	}{
		"operator-outputs":     {process.OperatorBlueprint(thinking).Outputs, `{"answer":{"type":"string"},"explanation":{"type":"string"},"outcome":{"type":"string"}}`},
		"gangolf-chat-inputs":  {process.GangolfChat("knowledge").Inputs, `{"message":{"type":"string"},"persona":{"type":"nodeRef","nodeType":"knowledge"}}`},
		"generator-outputs":    {process.GeneratorBlueprint(thinking).Outputs, `{"proposal":{"type":"object"}}`},
		"workflow-retry-input": {process.WorkflowRetryExample().Inputs, `{"failures":{"type":"integer"}}`},
	} {
		raw, err := json.Marshal(c.decls)
		if err != nil || string(raw) != c.want {
			t.Fatalf("%s serializes as %s", name, raw)
		}
	}
}

func TestImportExportPreservesDisclosure(t *testing.T) {
	text := map[string]process.Declaration{"text": {Type: "string"}}
	first, second := exportRoundTrip(t, disclosureBlueprint(2, text, map[string]process.Declaration{"summary": {Type: "object", Disclose: true}, "reply": {Type: "object"}}))
	for _, b := range []process.Blueprint{first, second} {
		if !b.Outputs["summary"].Disclose || b.Outputs["reply"].Disclose {
			t.Fatalf("marker moved or lost: %+v", b.Outputs)
		}
	}
	if raw, err := json.Marshal(second.Outputs); err != nil || string(raw) != `{"reply":{"type":"object"},"summary":{"type":"object","disclose":true}}` {
		t.Fatalf("exported marker spelled %s", raw)
	}
	var wire map[string]process.Declaration
	if err := json.Unmarshal([]byte(`{"summary":{"type":"object","disclose":true}}`), &wire); err != nil || !wire["summary"].Disclose {
		t.Fatal("wire marker not read")
	}
	if _, err := process.Import(context.Background(), newGraph(), disclosureBlueprint(2, text, map[string]process.Declaration{"summary": {Type: "array", Disclose: true}})); err == nil {
		t.Fatal("illegal disclosure imported")
	}
}

func TestDisclosedOutputBoundIsExact(t *testing.T) {
	outputs := map[string]process.Declaration{"summary": {Type: "object", Disclose: true}, "reply": {Type: "string"}}
	at := map[string]any{"summary": map[string]any{"t": strings.Repeat("a", 16384-len(`{"t":""}`))}, "reply": "UNDISCLOSED"}
	raw, declared, err := process.Disclosure(outputs, at)
	want, _ := json.Marshal(at["summary"])
	if !declared || err != nil || len(raw) != 16384 || string(raw) != string(want) {
		t.Fatalf("value at the bound not disclosed whole: %d bytes, %v", len(raw), err)
	}
	over := map[string]any{"summary": map[string]any{"t": strings.Repeat("a", 16385-len(`{"t":""}`))}, "reply": "UNDISCLOSED"}
	if raw, declared, err := process.Disclosure(outputs, over); !declared || err == nil || raw != nil {
		t.Fatalf("value one byte over the bound not refused: %d bytes", len(raw))
	}
	if raw, declared, err := process.Disclosure(map[string]process.Declaration{"reply": {Type: "string"}}, map[string]any{"reply": "UNDISCLOSED"}); declared || err != nil || raw != nil {
		t.Fatal("unmarked outputs disclosed")
	}
}
