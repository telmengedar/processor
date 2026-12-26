package process

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/loop"
	"maps"
	"math"
	"slices"
	"strings"
)

type taskPublisher struct {
	operator  *Operator
	allocated map[int64]bool
}

func (p *taskPublisher) CreateProcessNode(ctx context.Context, kind, name string) (int64, error) {
	id, err := p.operator.Store.CreateTaskNode(ctx, kind, name, p.operator.Profile.DefinitionRoot, 0)
	if id > 0 {
		p.allocated[id] = false
	}
	if err != nil {
		return id, err
	}
	observed, checkErr := p.operator.privateNode(ctx, id, p.operator.Profile.DefinitionRoot, kind)
	if checkErr != nil || observed.Name != name || observed.Content != "" {
		return id, failure("registry_unavailable", "allocation identity was not confirmed before writes")
	}
	p.allocated[id] = true
	return id, nil
}
func (p *taskPublisher) SetProcessContent(ctx context.Context, id int64, content string) error {
	if !p.allocated[id] {
		return failure("scope_denied", "publication may only write new allocations")
	}
	return p.operator.Store.SetProcessContent(ctx, id, content)
}
func (p *taskPublisher) SetProcessTextContent(ctx context.Context, id int64, content string) error {
	if !p.allocated[id] {
		return failure("scope_denied", "publication may only write new allocations")
	}
	return p.operator.Store.SetProcessTextContent(ctx, id, content)
}
func (p *taskPublisher) LinkProcessNodes(ctx context.Context, edge Edge) error {
	if !p.allocated[edge.Source] || !p.allocated[edge.Target] {
		return failure("scope_denied", "publication edge outside allocations")
	}
	return p.operator.Store.LinkProcessNodes(ctx, edge)
}

func schemaNarrows(candidate, allowed Schema) bool {
	if candidate.Type != allowed.Type || candidate.AdditionalProperties && !allowed.AdditionalProperties {
		return false
	}
	for _, key := range allowed.Required {
		if !slices.Contains(candidate.Required, key) {
			return false
		}
	}
	for key, property := range candidate.Properties {
		base, ok := allowed.Properties[key]
		if !ok {
			if !allowed.AdditionalProperties {
				return false
			}
		} else if !schemaNarrows(property, base) {
			return false
		}
	}
	if candidate.Items != nil {
		return allowed.Items != nil && schemaNarrows(*candidate.Items, *allowed.Items)
	}
	return true
}

func acceptsSelection(dispatcher Schema) bool {
	selection, declared := dispatcher.Properties["selection"]
	if !declared {
		return dispatcher.AdditionalProperties
	}
	if args, ok := selection.Properties["args"]; ok {
		selection.Properties = maps.Clone(selection.Properties)
		selection.Properties["args"] = Schema{Type: args.Type, AdditionalProperties: true}
	}
	return selection.validate(selectedValue(&selectedCall{Arguments: map[string]any{}})) == nil
}

func (o *Operator) admit(ctx context.Context, b Blueprint) (Blueprint, []string, error) {
	body, err := json.Marshal(b)
	if err != nil || len(body) > 16<<10 || b.Version != 2 || len(b.Nodes) > 16 || len(b.Edges) > 32 {
		return b, nil, failure("invalid_proposal", "generated blueprint bounds exceeded")
	}
	standard := o.taskDeclarations()
	if hashJSON(b.Inputs) != hashJSON(standard) || hashJSON(b.Outputs) != hashJSON(map[string]Declaration{"answer": {Type: "string"}}) {
		return b, nil, failure("invalid_proposal", "generated process contract differs from task contract")
	}
	tools := []string{}
	var registry *toolRegistry
	registered := map[int]eligibleTool{}
	for i := range b.Nodes {
		node := &b.Nodes[i]
		switch node.Type {
		case "process-step":
			refuse := func(err *Error) (Blueprint, []string, error) {
				err.where.Symbol = node.Symbol
				return b, nil, err
			}
			raw, _ := json.Marshal(node.Body)
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &fields) != nil {
				return refuse(failure("invalid_proposal", "invalid step"))
			}
			if _, ok := fields["model"]; ok {
				return refuse(failure("invalid_proposal", "generated model override forbidden"))
			}
			if _, ok := fields["thinking"]; ok {
				return refuse(failure("invalid_proposal", "generated thinking override forbidden"))
			}
			var step Step
			if decode(string(raw), &step) != nil {
				return refuse(failure("invalid_proposal", "invalid generated step"))
			}
			for _, value := range []any{step.Input, step.Output, step.Exports} {
				if err := taskArgumentBindings(value, o.contract()); err != nil {
					return refuse(asError(err, "invalid_proposal"))
				}
			}
			for _, item := range step.Context {
				if err := taskArgumentBindings(item.Value, o.contract()); err != nil {
					return refuse(asError(err, "invalid_proposal"))
				}
			}
			if step.Kind == "judgement" {
				fields["thinking"], _ = json.Marshal(o.Profile.Thinking)
				updated, _ := json.Marshal(fields)
				if json.Unmarshal(updated, &node.Body) != nil {
					return refuse(failure("invalid_proposal", "thinking normalization failed"))
				}
			}
		case "process-tool":
			raw, _ := json.Marshal(node.Body)
			var tool Tool
			if decode(string(raw), &tool) != nil || tool.Code != 0 {
				return b, nil, failure("invalid_proposal", "generated tool implementation forbidden")
			}
			if tool.Builtin == "memorize" || tool.Memory != nil || tool.Builtin == "graphApply" || tool.GraphWrite != nil {
				return b, nil, failure("needs_authority", "critical writes require a qualified authority route")
			}
			identity := tool.Builtin
			if tool.Builtin == "" {
				if registry == nil {
					read, err := o.readToolRegistry(ctx)
					if err != nil {
						return b, nil, err
					}
					registry = &read
				}
				match, found := registry.named(tool.Name)
				if !found || tool.Version != 2 || !schemaNarrows(tool.Schema, match.Tool.Schema) {
					return b, nil, failure("missing_capability", "tool is not in the inbound catalogue")
				}
				registered[i] = match
				identity = codeIdentity(match.Code.SHA256)
			} else {
				allowed := false
				for _, base := range o.Profile.Catalogue {
					if tool.Version == 2 && tool.Name == base.Name && tool.Builtin == base.Builtin && schemaNarrows(tool.Schema, base.Schema) {
						allowed = true
					}
				}
				if !allowed {
					return b, nil, failure("missing_capability", "tool is not in the inbound catalogue")
				}
				if tool.Builtin == "execute_selected_tool" && !acceptsSelection(tool.Schema) {
					return b, nil, failure("invalid_proposal", "dispatcher selection schema must accept kind, toolId and args")
				}
			}
			if !slices.Contains(tools, identity) {
				tools = append(tools, identity)
			}
		case "process-tool-code":
			return b, nil, failure("invalid_proposal", "generated tool implementation forbidden")
		case "process-prompt-template":
			if _, ok := node.Body.(string); !ok {
				return b, nil, failure("invalid_proposal", "prompt must be raw text")
			}
		case "process-step-code":
			source, ok := node.Body.(string)
			if !ok {
				return b, nil, failure("invalid_proposal", "code must be reviewed raw text")
			}
			matched := false
			for _, member := range o.Profile.Snippets {
				if Hash(source) == member.SHA256 {
					n, found, err := o.Store.OperatorNode(ctx, member.ID)
					if err != nil {
						return b, nil, err
					}
					matched = found && n.Content == source && n.Type == "process-step-code"
				}
			}
			if !matched {
				return b, nil, failure("invalid_proposal", "generated Python source is not an approved snippet")
			}
		default:
			return b, nil, failure("invalid_proposal", "generated undeclared data member forbidden")
		}
	}
	normalized, _ := json.Marshal(b)
	if len(normalized) > 16<<10 {
		return b, nil, failure("invalid_proposal", "normalized blueprint exceeds byte bound")
	}
	for _, i := range slices.Sorted(maps.Keys(registered)) {
		symbol := freshSymbol(b.Nodes)
		var fields map[string]json.RawMessage
		raw, _ := json.Marshal(b.Nodes[i].Body)
		_ = json.Unmarshal(raw, &fields)
		fields["code"], _ = json.Marshal(map[string]string{"nodeRef": symbol})
		updated, _ := json.Marshal(fields)
		_ = json.Unmarshal(updated, &b.Nodes[i].Body)
		b.Nodes = append(b.Nodes, DraftNode{Symbol: symbol, Type: toolCodeType, Name: registered[i].Tool.Name, Body: registered[i].source})
	}
	staged := &draftGraph{nodes: map[int64]loop.Anchor{}}
	publication, err := Import(ctx, staged, b)
	if err != nil {
		return b, nil, err
	}
	snapshot, err := Load(ctx, staged, Request{ProcessID: publication.ProcessID})
	if err != nil {
		return b, nil, err
	}
	if err = checkWiring(snapshot); err != nil {
		return b, nil, symbolic(err, publication.Members)
	}
	slices.Sort(tools)
	return b, tools, nil
}

func refusedStep(b Blueprint, refusal error) string {
	where, _ := LocationOf(refusal)
	named := slices.DeleteFunc(slices.Clone(b.Nodes), func(node DraftNode) bool { return node.Symbol != where.Symbol })
	if where.Symbol == "" || len(named) != 1 || named[0].Type != "process-step" {
		return ""
	}
	var step Step
	raw, _ := json.Marshal(named[0].Body)
	_ = json.Unmarshal(raw, &step)
	if !pathKey.MatchString(step.Key) {
		return ""
	}
	return step.Key
}

func freshSymbol(nodes []DraftNode) string {
	for n := 1; ; n++ {
		symbol := fmt.Sprintf("toolcode%d", n)
		if !slices.ContainsFunc(nodes, func(node DraftNode) bool { return node.Symbol == symbol }) {
			return symbol
		}
	}
}

func (o *Operator) privateNode(ctx context.Context, id int64, root int64, kind string) (RegistryNode, error) {
	n, ok, err := o.Store.OperatorNode(ctx, id)
	if err != nil || !ok || n.RootNodeID != root || n.Access != 0 || n.OwnerID != o.Profile.PrincipalID || kind != "" && n.Type != kind {
		return n, failure("registry_unavailable", "private node readback failed")
	}
	return n, nil
}

func (o *Operator) writeRecord(ctx context.Context, kind, name string, root int64, value any, links []int64) (int64, error) {
	body, err := json.Marshal(value)
	if err != nil || len(body) > recordBound {
		return 0, failure("registry_unavailable", "control record exceeds bound")
	}
	id, err := o.Store.CreateTaskNode(ctx, kind, name, root, 0)
	if err != nil {
		return id, err
	}
	allocated, checkErr := o.privateNode(ctx, id, root, kind)
	if checkErr != nil || allocated.Name != name || allocated.Content != "" {
		return id, failure("registry_unavailable", "control allocation was not confirmed before writes")
	}
	if err = o.Store.SetProcessContent(ctx, id, string(body)); err != nil {
		return id, err
	}
	for _, target := range links {
		if target > 0 {
			if err = o.Store.LinkProcessNodes(ctx, Edge{Source: id, Target: target, LinkType: "None"}); err != nil {
				return id, err
			}
		}
	}
	observed, err := o.privateNode(ctx, id, root, kind)
	if err != nil || Hash(observed.Content) != Hash(string(body)) {
		return id, failure("registry_unavailable", "control record readback failed")
	}
	return id, nil
}

func (o *Operator) changeStatus(ctx context.Context, id int64, status string) error {
	return o.changeRecordStatus(ctx, id, "process-capability", status)
}

func (o *Operator) changeRecordStatus(ctx context.Context, id int64, kind, status string) error {
	if _, err := o.privateNode(ctx, id, o.Profile.RegistryRoot, kind); err != nil {
		return err
	}
	if err := o.Store.SetTaskStatus(ctx, id, status); err != nil {
		return err
	}
	n, err := o.privateNode(ctx, id, o.Profile.RegistryRoot, kind)
	if err != nil || n.Status != status {
		return failure("registry_unavailable", "lifecycle readback failed")
	}
	return nil
}

func (s *taskScope) recordGap(ctx context.Context, gap map[string]any) (any, error) {
	o := s.operator
	id, err := o.writeRecord(ctx, "capability-gap", "Unmet task capability", o.Profile.ControlRoot, gap, nil)
	if err == nil && gap["outcome"] == "missing_capability" && o.Profile.ToolGenerator.ID > 0 {
		s.generateTool(ctx, id, gap["explanation"].(string))
	}
	return map[string]any{"outcome": gap["outcome"], "explanation": gap["explanation"], "gapId": id}, err
}

func (s *taskScope) publish(ctx context.Context, args map[string]any) (any, error) {
	if action, _ := args["action"].(string); action == "reject" {
		if len(args) != 3 {
			return nil, failure("tool_input", "invalid rejection envelope")
		}
		id, ok := nodeID(args["descriptorId"])
		reason, valid := args["reason"].(string)
		cap, offered := s.published[id]
		if s.operator.grounded {
			g := s.grounding
			if !ok || len(args) != 3 || g == nil || !g.dispatched || g.accepted || !g.rejected || g.err != nil || g.cap.DescriptorID != id || s.current.DescriptorID != id || g.cap.DescriptorHash != s.current.DescriptorHash || g.cap.Process != s.current.Process || g.verifier != s.operator.Profile.Operator || g.evidence.Execution != s.budget.Executions || hashJSON(s.arguments()) != g.contextHash {
				return nil, failure("scope_denied", "rejection acknowledgement lacks current confirmed verdict")
			}
			return map[string]any{"rejected": id}, nil
		}
		if !ok || !valid || !offered || len(reason) > 2048 || strings.TrimSpace(reason) == "" {
			return nil, failure("tool_input", "rejection requires this task's exact published revision")
		}
		evidence, err := s.operator.recordRejection(ctx, cap, reason, 0)
		if err != nil {
			return map[string]any{"repairIds": []int64{evidence.ID}, "phase": "negative_feedback"}, err
		}
		if err = s.operator.changeStatus(ctx, id, "failed"); err != nil {
			return map[string]any{"rejection": evidence}, err
		}
		s.lastFailure = map[string]any{"code": "assessment_rejected", "reason": reason, "processHash": cap.Process.Hash}
		return map[string]any{"rejected": id, "rejection": evidence}, nil
	}
	if len(args) != 2 || args["action"] != "publish" {
		return nil, failure("tool_input", "invalid publication envelope")
	}
	if err := s.refuseAfterOutbound(); err != nil {
		return nil, err
	}
	s.attempt = taskFailure{Stage: "publication"}
	raw, err := json.Marshal(args["proposal"])
	if err != nil || len(raw) > 18<<10 {
		return nil, failure("invalid_proposal", "proposal exceeds bound")
	}
	var proposal Proposal
	if decode(string(raw), &proposal) != nil {
		return nil, failure("invalid_proposal", "invalid closed proposal")
	}
	if proposal.Outcome == "missing_capability" || proposal.Outcome == "needs_authority" {
		if proposal.Blueprint != nil || strings.TrimSpace(proposal.Explanation) == "" || len(proposal.Explanation) > 2048 {
			return nil, failure("invalid_proposal", "gap requires a bounded explanation without executable source")
		}
		return s.recordGap(ctx, map[string]any{"outcome": proposal.Outcome, "explanation": proposal.Explanation})
	}
	if proposal.Outcome != "propose" || proposal.Blueprint == nil || len(proposal.TaskClass) > 256 || strings.TrimSpace(proposal.TaskClass) == "" || len(proposal.Applicability) > 512 || len(proposal.Exclusions) > 256 || len(proposal.Examples) > 2 {
		return nil, failure("invalid_proposal", "invalid generated descriptor")
	}
	if err := requiredPaths(proposal.Parameters, s.operator.contract()); err != nil {
		return nil, err
	}
	canonical := hashJSON(proposal.Blueprint)
	if s.drafts[canonical] {
		return nil, failure("invalid_proposal", "identical failed draft cannot be republished")
	}
	s.drafts[canonical] = true
	b, tools, err := s.operator.admit(ctx, *proposal.Blueprint)
	if err == nil {
		err = s.operator.Engine.Python.Admit(ctx, b)
	}
	if err != nil {
		s.attempt.Step = refusedStep(*proposal.Blueprint, err)
		code := asError(err, "invalid_proposal").Code
		if code == "missing_capability" || code == "needs_authority" {
			s.attempt.cause = asError(err, code)
			return s.recordGap(ctx, map[string]any{"outcome": code, "explanation": asError(err, code).Message, "proposalHash": canonical})
		}
		s.attempt.refusal = code
		return nil, err
	}
	missing, err := requiredInput(proposal.Parameters, s.arguments(), s.operator.contract())
	if err != nil {
		return nil, err
	}
	if missing != "" {
		return needsInput(missing), nil
	}
	previous := int64(0)
	if s.generated && s.current.DescriptorID > 0 {
		previous = s.current.DescriptorID
	}
	draftCap := Capability{Previous: previous, ContractVersion: s.operator.contract(), Process: Identity{ID: math.MaxInt64, Name: b.Name, Hash: strings.Repeat("f", 64)}, TaskClass: proposal.TaskClass, Applicability: proposal.Applicability, Exclusions: proposal.Exclusions, Examples: proposal.Examples, Parameters: proposal.Parameters, Inputs: b.Inputs, Outputs: b.Outputs, Tools: tools, Effects: effectsForTools(tools), Generator: s.operator.Profile.Generator, CatalogueHash: hashJSON(s.operator.Profile.Catalogue)}
	if raw, _ := json.Marshal(draftCap); len(raw) > 2048 {
		return nil, failure("invalid_proposal", "descriptor exceeds2048bytes before publication")
	}

	publisher := &taskPublisher{operator: s.operator, allocated: map[int64]bool{}}
	repair := publicationRepair{publisher: publisher}
	publication, err := Import(ctx, publisher, b)
	repair.process.ID = publication.ProcessID
	if publication.ProcessID > 0 {
		s.attempt.Process = &Identity{ID: publication.ProcessID}
	}
	if err != nil {
		return repair.details("definition_write"), err
	}
	for id := range publisher.allocated {
		if _, err = s.operator.privateNode(ctx, id, s.operator.Profile.DefinitionRoot, ""); err != nil {
			return repair.details("definition_readback"), err
		}
	}
	snapshot, err := Load(ctx, operatorGraph{operator: s.operator}, Request{ProcessID: publication.ProcessID})
	if err != nil {
		return repair.details("definition_load"), err
	}
	s.attempt.Process.Hash = snapshot.Hash
	if _, err = s.operator.recheck(ctx, snapshot); err != nil {
		return repair.details("definition_admission"), err
	}
	repair.process.SHA256 = snapshot.Hash

	cap := Capability{Previous: previous, ContractVersion: s.operator.contract(), Process: Identity{ID: snapshot.ID, Name: snapshot.Name, Hash: snapshot.Hash}, TaskClass: proposal.TaskClass, Applicability: proposal.Applicability, Exclusions: proposal.Exclusions, Examples: proposal.Examples, Parameters: proposal.Parameters, Inputs: snapshot.Definition.Inputs, Outputs: snapshot.Definition.Outputs, Tools: tools, Effects: effectsForTools(tools), Generator: s.operator.Profile.Generator, CatalogueHash: hashJSON(s.operator.Profile.Catalogue)}

	body, _ := json.Marshal(cap)
	if len(body) > 2048 {
		return repair.details("descriptor_size"), failure("invalid_proposal", "descriptor exceeds2048bytes")
	}
	id, err := s.operator.writeRecord(ctx, "process-capability", proposal.TaskClass, s.operator.Profile.RegistryRoot, cap, []int64{snapshot.ID})
	repair.descriptor = Member{ID: id, SHA256: Hash(string(body))}
	if err != nil {
		return repair.details("descriptor_write"), err
	}
	repair.descriptorConfirmed = true
	cap.DescriptorID = id
	cap.DescriptorHash = repair.descriptor.SHA256
	if previous > 0 {
		if err = s.operator.Store.LinkProcessNodes(ctx, Edge{Source: id, Target: previous, LinkType: "Unidirectional", Context: "supersedes"}); err != nil {
			return repair.details("descriptor_links"), err
		}
	}
	if err = s.operator.descriptorLinks(ctx, cap); err != nil {
		return repair.details("descriptor_link_readback"), err
	}
	if err = s.operator.changeStatus(ctx, id, "active"); err != nil {
		return repair.details("active_status"), err
	}
	if _, err = s.operator.currentCapability(ctx, cap); err != nil {
		return repair.details("active_readback"), err
	}
	marker, err := s.operator.commitPublication(ctx, cap, &repair)
	if err != nil {
		return repair.details("publication_marker"), err
	}
	s.published[id] = cap
	return map[string]any{"outcome": "published", "capability": cap, "publication": marker}, nil
}
