package process

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

func placeholderPrompts(b Blueprint) Blueprint {
	b.Nodes = slices.Clone(b.Nodes)
	for i, n := range b.Nodes {
		if n.Type == "process-prompt-template" {
			b.Nodes[i].Body = "Placeholder instruction for " + n.Symbol + "."
		}
	}
	return b
}

func withNode[T any](b Blueprint, symbol string, change func(*T)) Blueprint {
	b.Nodes = slices.Clone(b.Nodes)
	for i, n := range b.Nodes {
		if n.Symbol == symbol {
			body := n.Body.(T)
			change(&body)
			b.Nodes[i].Body = body
		}
	}
	return b
}

func withPrompt(b Blueprint, symbol, text string) Blueprint {
	b.Nodes = slices.Clone(b.Nodes)
	for i, n := range b.Nodes {
		if n.Symbol == symbol {
			b.Nodes[i].Body = text
		}
	}
	return b
}

func withEdgeSource(b Blueprint, from, to, source string) Blueprint {
	b.Edges = slices.Clone(b.Edges)
	for i, e := range b.Edges {
		if e.From == from && e.To == to {
			b.Edges[i].From = source
		}
	}
	return b
}

func withEdgeTarget(b Blueprint, from, to, target string) Blueprint {
	b.Edges = slices.Clone(b.Edges)
	for i, e := range b.Edges {
		if e.From == from && e.To == to {
			b.Edges[i].To = target
		}
	}
	return b
}

func withInput(b Blueprint, name string) Blueprint {
	b.Inputs = maps.Clone(b.Inputs)
	b.Inputs[name] = Declaration{Type: "string"}
	return b
}

func groundedAdmission(t *testing.T, operator, generator Blueprint, change func(*OperatorProfile, *operatorFixtureStore)) error {
	t.Helper()
	o, store, _ := groundingFixture(t, nil)
	p := o.Profile
	for i, b := range []Blueprint{operator, generator} {
		pub, err := Import(context.Background(), &taskPublisher{operator: o, allocated: map[int64]bool{}}, b)
		if err != nil {
			t.Fatal("fixture blueprint was not importable", err)
		}
		pin := Member{ID: pub.ProcessID, SHA256: Hash(store.nodes[pub.ProcessID].Content)}
		if i == 0 {
			p.Operator = pin
		} else {
			p.Generator = pin
		}
	}
	if change != nil {
		change(&p, store)
	}
	_, err := NewOperator(context.Background(), o.Engine, store, p, "fixture-credential")
	return err
}

func groundedRoles() (Blueprint, Blueprint) {
	thinking := completion.NamedThinking("medium")
	return placeholderPrompts(OperatorBlueprintGrounded(thinking)), placeholderPrompts(GeneratorBlueprintGrounded(thinking))
}

func TestNewOperatorAdmitsGroundedRolesWhateverTheirPromptText(t *testing.T) {
	operator, generator := groundedRoles()
	for name, texts := range map[string][2]string{"placeholder": {"Placeholder instruction for assess_prompt.", "Placeholder instruction for prompt."}, "other": {"Judge the answer.", "Propose a workflow."}} {
		t.Run(name, func(t *testing.T) {
			if err := groundedAdmission(t, withPrompt(operator, "assess_prompt", texts[0]), withPrompt(generator, "prompt", texts[1]), nil); err != nil {
				t.Fatal("grounded roles refused for their prompt text", err)
			}
		})
	}
}

func TestNewOperatorRefusesGroundedRolesThatBreakANativeInvariant(t *testing.T) {
	operator, generator := groundedRoles()
	low := completion.NamedThinking("low")
	cases := map[string]struct {
		operator, generator Blueprint
		change              func(*OperatorProfile, *operatorFixtureStore)
		message             string
	}{
		"operator pin hash":  {operator: operator, generator: generator, change: func(p *OperatorProfile, _ *operatorFixtureStore) { p.Operator.SHA256 = Hash("other revision") }, message: "system process pin does not match realm"},
		"generator pin hash": {operator: operator, generator: generator, change: func(p *OperatorProfile, _ *operatorFixtureStore) { p.Generator.SHA256 = Hash("other revision") }, message: "system process pin does not match realm"},
		"contract version 2": {operator: operator, generator: generator, change: func(p *OperatorProfile, store *operatorFixtureStore) {
			var manifest HandbookManifest
			_ = decode(store.nodes[p.LocalManifest.ID].Content, &manifest)
			manifest.ContractVersion = 2
			raw, _ := json.Marshal(manifest)
			_ = store.SetProcessContent(context.Background(), p.LocalManifest.ID, string(raw))
			p.LocalManifest.SHA256 = Hash(string(raw))
			p.SourceRelease.SHA256 = p.LocalManifest.SHA256
		}, message: "unsupported handbook release contract"},
		"operator signature":         {operator: withInput(operator, "audience"), generator: generator, message: "system process signature does not match handbook"},
		"generator signature":        {operator: operator, generator: withInput(generator, "audience"), message: "system process signature does not match handbook"},
		"operator foreign builtin":   {operator: withNode(operator, "find", func(tool *Tool) { tool.Builtin = "read_node" }), generator: generator, message: "system process exceeds its control-plane role"},
		"generator operator builtin": {operator: operator, generator: withNode(generator, "submission", func(tool *Tool) { tool.Builtin = "find_process" }), message: "system process exceeds its control-plane role"},
		"operator step model":        {operator: withNode(operator, "query", func(step *Step) { step.Model = "other-model" }), generator: generator, message: "reviewed system process differs from bound model profile"},
		"operator step thinking":     {operator: withNode(operator, "choose", func(step *Step) { step.Thinking = low }), generator: generator, message: "reviewed system process differs from bound model profile"},
		"generator step thinking":    {operator: operator, generator: withNode(generator, "propose", func(step *Step) { step.Thinking = low }), message: "reviewed system process differs from bound model profile"},
		"assessor key":               {operator: withNode(operator, "assess", func(step *Step) { step.Key = "review" }), generator: generator, message: "grounding assessor role is not admitted"},
		"assessor without evidence": {operator: withNode(operator, "assess", func(step *Step) {
			input := map[string]any{}
			for key, value := range step.Input.(map[string]any) {
				if key != "evidence" {
					input[key] = value
				}
			}
			step.Input = input
		}), generator: generator, message: "grounding assessor role is not admitted"},
		"assessment dispatch input": {operator: withNode(operator, "assessment_dispatch", func(step *Step) {
			step.Input = map[string]any{"selection": carried("selection"), "capability": carried("answer")}
		}), generator: generator, message: "grounding assessor dispatch path is not admitted"},
		"assessor second successor": {operator: func() Blueprint {
			b := operator
			b.Edges = append(slices.Clone(b.Edges), DraftEdge{From: "assess", To: "finish", When: &Predicate{Path: "accepted", Equals: true}})
			return b
		}(), generator: generator, message: "grounding assessor dispatch path is not admitted"},
		"dispatch key": {operator: withNode(operator, "assessment_dispatch", func(step *Step) { step.Key = "verdict_dispatch" }), generator: generator, message: "grounding assessor role is not admitted"},
		"assessor second tool": {operator: func() Blueprint {
			b := operator
			b.Edges = append(slices.Clone(b.Edges), DraftEdge{From: "query_submission", To: "assess", Role: "tool"})
			return b
		}(), generator: generator, message: "grounding assessor role is not admitted"},
		"assessor context": {operator: withNode(operator, "assess", func(step *Step) {
			step.Context = []ContextItem{{Key: "note", Value: argument("task")}}
		}), generator: generator, message: "grounding assessor role is not admitted"},
		"assessment dispatch builtin": {operator: withEdgeSource(operator, "dispatch", "assessment_dispatch", "query_submission"), generator: generator, message: "grounding assessor role is not admitted"},
		"assessor successor": {operator: func() Blueprint {
			b := withEdgeTarget(operator, "assess", "assessment_dispatch", "assessment_route")
			b.Edges = append(b.Edges, DraftEdge{From: "child_route", To: "assessment_dispatch", Name: "verify"})
			return b
		}(), generator: generator, message: "grounding assessor dispatch path is not admitted"},
		"verdict tool builtin": {operator: withNode(operator, "assessment_submission", func(tool *Tool) { tool.Builtin = "find_process" }), generator: generator, message: "grounding verdict schema is not admitted"},
		"verdict tool name":    {operator: withNode(operator, "assessment_submission", func(tool *Tool) { tool.Name = "verdict_submission" }), generator: generator, message: "grounding verdict schema is not admitted"},
		"verdict tool schema": {operator: withNode(operator, "assessment_submission", func(tool *Tool) {
			tool.Schema = objectSchema(map[string]Schema{"accepted": {Type: "boolean"}, "explanation": {Type: "string"}}, "accepted", "explanation")
		}), generator: generator, message: "grounding verdict schema is not admitted"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := groundedAdmission(t, c.operator, c.generator, c.change)
			if e := asError(err, ""); err == nil || e.Code != "invalid_operator_config" || e.Message != c.message {
				t.Fatalf("admission = %v, want invalid_operator_config %q", err, c.message)
			}
		})
	}
}
