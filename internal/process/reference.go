package process

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type Reference struct {
	Kind string `json:"kind"`
	Role string `json:"role"`
}

func referenceEdge(edge Edge) (Reference, bool, error) {
	var marker map[string]json.RawMessage
	if json.Unmarshal([]byte(edge.Context), &marker) != nil {
		if strings.Contains(edge.Context, "process-reference") {
			return Reference{}, true, fmt.Errorf("malformed reference")
		}
		return Reference{}, false, nil
	}
	var kind string
	_ = json.Unmarshal(marker["kind"], &kind)
	if kind != "process-reference" {
		return Reference{}, false, nil
	}
	var ref Reference
	if decode(edge.Context, &ref) != nil || edge.LinkType != "Unidirectional" || edge.Source == edge.Target || ref.Role != "prompt" && ref.Role != "userPrompt" && ref.Role != "tool" && ref.Role != "code" {
		return ref, true, fmt.Errorf("invalid directed reference")
	}
	return ref, true, nil
}

func resolveReferences(ctx context.Context, g Graph, s *Snapshot) ([]Edge, error) {
	refs := []Edge{}
	pairs := map[[2]int64]bool{}
	for _, id := range inMemberOrder(s.Definition, s.Steps) {
		step := s.Steps[id]
		if step.Prompt != "" || step.Tool != 0 || len(step.Tools) > 0 {
			return nil, failure("invalid_definition", "v2 capabilities and prompts require inbound references").at(id, "")
		}
		links, err := g.Links(ctx, id)
		if err != nil {
			return nil, failure("graph_unavailable", "reference read failed")
		}
		prompts := 0
		for _, edge := range links {
			ref, relevant, err := referenceEdge(edge)
			if err != nil {
				return nil, failure("invalid_definition", err.Error()).at(id, "")
			}
			if !relevant {
				continue
			}
			if edge.Target != id {
				return nil, failure("invalid_definition", "reference must point into step").at(id, "")
			}
			node, ok := s.Nodes[edge.Source]
			if !ok {
				return nil, failure("invalid_definition", "reference outside members").at(id, "")
			}
			pair := [2]int64{min(edge.Source, edge.Target), max(edge.Source, edge.Target)}
			if pairs[pair] {
				return nil, failure("invalid_definition", "repeated reference pair").at(id, "")
			}
			pairs[pair] = true
			switch ref.Role {
			case "code":
				if node.Type != "process-step-code" || step.Kind == "return" || step.codeID != 0 {
					return nil, failure("invalid_definition", "invalid code reference").at(id, "")
				}
				step.codeID = edge.Source
			case "prompt":
				if node.Type != "process-prompt-template" || step.Kind != "judgement" {
					return nil, failure("invalid_definition", "wrong prompt reference type").at(id, "")
				}
				prompts++
				step.Prompt = node.Content
				step.templateID = edge.Source
			case "userPrompt":
				if node.Type != "process-prompt-template" || step.Kind != "judgement" || step.userTemplateID != 0 {
					return nil, failure("invalid_definition", "invalid user prompt reference").at(id, "")
				}
				step.userPrompt = node.Content
				step.userTemplateID = edge.Source
			case "tool":
				if (s.Tools[edge.Source].Builtin == "graphApply" || s.Tools[edge.Source].Builtin == "graphList") && step.Kind != "action" {
					return nil, failure("invalid_definition", s.Tools[edge.Source].Builtin+" is deterministic action only").at(id, "")
				}
				if node.Type != "process-tool" || step.Kind != "action" && step.Kind != "judgement" {
					return nil, failure("invalid_definition", "wrong tool reference type").at(id, "")
				}
				if step.Kind == "action" {
					if step.Tool != 0 {
						return nil, failure("invalid_definition", "action requires exactly one tool").at(id, "")
					}
					step.Tool = edge.Source
				} else {
					step.Tools = append(step.Tools, edge.Source)
				}
			}
			refs = append(refs, edge)
		}
		if step.Kind == "judgement" && prompts != 1 {
			return nil, failure("invalid_definition", "judgement requires exactly one prompt").at(id, "")
		}
		sort.Slice(step.Tools, func(i, j int) bool { return step.Tools[i] < step.Tools[j] })
		s.Steps[id] = step
	}
	for _, id := range inMemberOrder(s.Definition, s.Tools) {
		tool := s.Tools[id]
		if tool.Code != 0 {
			source, ok := s.Nodes[tool.Code]
			if !ok || source.Type != "process-tool-code" {
				return nil, failure("invalid_definition", "code names no tool source member").at(id, "code")
			}
			tool.source = source.Content
			s.Tools[id] = tool
		}
		if tool.Builtin == "graphList" {
			if tool.GraphRead == nil || !tool.GraphRead.Validate() {
				return nil, failure("invalid_definition", "invalid graph read scope").at(id, "graphRead")
			}
			if _, ok := s.Nodes[tool.GraphRead.Root]; !ok {
				return nil, failure("invalid_definition", "graph read root not declared").at(id, "graphRead")
			}
		} else if tool.GraphRead != nil {
			return nil, failure("invalid_definition", "graphRead on unrelated tool").at(id, "graphRead")
		}
		if tool.Builtin == "graphApply" {
			if tool.GraphWrite == nil || tool.GraphWrite.Validate() != nil {
				return nil, failure("invalid_definition", "invalid graph write scope").at(id, "graphWrite")
			}
			if _, ok := s.Nodes[tool.GraphWrite.Root]; !ok {
				return nil, failure("invalid_definition", "graph root not declared").at(id, "graphWrite")
			}
		} else if tool.GraphWrite != nil {
			return nil, failure("invalid_definition", "graph placement on unrelated tool").at(id, "graphWrite")
		}
		if tool.Builtin == "memorize" {
			m := tool.Memory
			if m == nil || m.Root <= 0 || m.Anchor <= 0 || strings.TrimSpace(m.Type) == "" {
				return nil, failure("invalid_definition", "invalid memory target").at(id, "memory")
			}
			if _, ok := s.Nodes[m.Root]; !ok {
				return nil, failure("invalid_definition", "memory root not declared").at(id, "memory")
			}
			if _, ok := s.Nodes[m.Anchor]; !ok {
				return nil, failure("invalid_definition", "memory anchor not declared").at(id, "memory")
			}
		} else if tool.Memory != nil {
			return nil, failure("invalid_definition", "memory placement on unrelated tool").at(id, "memory")
		}
	}
	return refs, nil
}

func validateStepV2(step Step, s *Snapshot) error {
	if step.Model != "" {
		if err := step.Model.Validate(); err != nil {
			return err
		}
		if step.Kind != "judgement" {
			return fmt.Errorf("model selection requires a v2 judgement")
		}
	}
	if err := step.Thinking.Validate(); err != nil {
		return err
	}
	if step.Kind != "judgement" && !step.Thinking.IsZero() {
		return fmt.Errorf("thinking requires a v2 judgement")
	}
	if step.Version != 2 {
		return fmt.Errorf("v2 requires v2 step")
	}
	exception := s.Definition.Exception != 0 && s.Steps[s.Definition.Exception].Key == step.Key
	contextKeys := map[string]bool{"input": true}
	for _, site := range BindingSites(step) {
		switch site.Field {
		case "input":
			if step.codeID != 0 {
				input, ok := step.Input.(map[string]any)
				if !ok {
					return fmt.Errorf("script input must be an object")
				}
				if _, ok := input["result"]; ok {
					return fmt.Errorf("result is runtime reserved")
				}
			}
		case "exports":
			if step.Exports != nil {
				exports, ok := step.Exports.(map[string]any)
				if !ok {
					return fmt.Errorf("exports must be an object")
				}
				if _, ok := exports["receipts"]; ok {
					return fmt.Errorf("receipts is runtime reserved")
				}
			}
		case "context":
			item := site.item
			if contextKeys[item.Key] || !pathKey.MatchString(item.Key) {
				return fmt.Errorf("invalid context key")
			}
			contextKeys[item.Key] = true
			if item.Node > 0 {
				if item.Value != nil || item.ToolResult {
					return fmt.Errorf("invalid context node")
				}
				if _, ok := s.Nodes[item.Node]; !ok {
					return fmt.Errorf("undeclared context node")
				}
			}
		}
		if err := checkStepBinding(site.Value, s.Definition.Inputs, site.Exports, site.Exports && step.codeID != 0, site.Exception && exception); err != nil {
			return inField(site.Field, err)
		}
	}
	switch step.Kind {
	case "code":
		if step.codeID == 0 || step.Tool != 0 || step.Prompt != "" || len(step.Tools) > 0 || len(step.Context) > 0 || step.Output != nil {
			return fmt.Errorf("invalid code step")
		}
	case "action":
		if step.Tool <= 0 || step.Prompt != "" || step.Output != nil || len(step.Tools) > 0 || len(step.Context) > 0 {
			return fmt.Errorf("invalid action")
		}
	case "judgement":
		if step.Prompt == "" || step.Tool != 0 || step.Output != nil {
			return fmt.Errorf("invalid judgement")
		}
		referenced := map[string]bool{}
		for _, text := range []string{step.Prompt, step.userPrompt} {
			paths, err := templatePaths(text)
			if err != nil {
				return err
			}
			for _, path := range paths {
				key := strings.Split(path, ".")[0]
				if !contextKeys[key] {
					return fmt.Errorf("unknown template context")
				}
				referenced[key] = true
			}
		}
		if step.userTemplateID != 0 {
			if step.userPrompt == "" {
				return fmt.Errorf("invalid judgement")
			}
			if (step.Input != nil || step.codeID != 0) && !referenced["input"] {
				return inField("input", fmt.Errorf("input is referenced by neither template"))
			}
			for _, item := range step.Context {
				if !item.ToolResult && !referenced[item.Key] {
					return inField("context", fmt.Errorf("context %q is referenced by neither template", item.Key))
				}
			}
		}
		names := map[string]bool{}
		for _, id := range step.Tools {
			tool := s.Tools[id]
			if tool.Builtin == "execute_selected_tool" || names[tool.Name] {
				return fmt.Errorf("invalid judgement tools")
			}
			names[tool.Name] = true
		}
	case "return":
		if step.Output == nil || step.Tool != 0 || step.Prompt != "" || len(step.Tools) > 0 || step.Input != nil || len(step.Context) > 0 || step.Exports != nil {
			return fmt.Errorf("invalid return")
		}
	default:
		return fmt.Errorf("unsupported step")
	}
	return nil
}
