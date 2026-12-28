package process

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

func (e *Engine) operatorTool(ctx context.Context, tool Tool, args map[string]any, step int64) any {
	if e.scope == nil || !e.scope.privileged(step, tool.Builtin) {
		return map[string]any{"ok": false, "error": failure("tool_not_allowed", "operator control privilege is unavailable")}
	}
	var value any
	var err error
	e.scope.attempt = taskFailure{}
	switch tool.Builtin {
	case "find_process":
		value, err = e.scope.find(ctx, args)
	case "publish_process":
		value, err = e.scope.publish(ctx, args)
	case "call_process":
		value, err = e.scope.call(ctx, args)
	}
	var failureValue *Error
	if err != nil {
		failureValue = asError(err, "operator_failed")
		if repair, ok := value.(map[string]any); ok && repair["repairIds"] != nil {
			e.scope.repair = repair
			e.scope.controlError = asError(err, "registry_unavailable")
		} else if failureValue.Code == "invalid_argument_shape" || failureValue.Code == "registry_unavailable" || failureValue.Code == "publication_unknown" || failureValue.Code == "task_budget" || failureValue.Code == "process_cancelled" {
			e.scope.controlError = failureValue
		}
	}
	e.scope.failOperation(ctx, failureValue)
	if err != nil {
		result := map[string]any{"ok": false, "error": failureValue}
		if value != nil {
			result["repair"] = value
		}
		return result
	}
	return map[string]any{"ok": true, "value": value}
}

func (s *taskScope) find(ctx context.Context, args map[string]any) (any, error) {
	query, ok := args["query"].(string)
	if !ok || len(args) != 1 || strings.TrimSpace(query) == "" || len(query) > 256 || !utf8.ValidString(query) {
		return nil, failure("tool_input", "discovery requires one bounded semantic query")
	}
	active, err := s.operator.Store.FindCapabilities(ctx, query, s.operator.Profile.RegistryRoot, []string{"active"}, 6)
	if err != nil {
		return nil, err
	}
	inactive, err := s.operator.Store.FindCapabilities(ctx, query, s.operator.Profile.RegistryRoot, []string{"failed", "retired"}, 3)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"active": []Capability{}, "negative": []Capability{}, "excludedForBytes": 0}
	for _, group := range []struct {
		name  string
		rows  []RegistryNode
		limit int
	}{{"active", active, 6}, {"negative", inactive, 3}} {
		if len(group.rows) > group.limit {
			group.rows = group.rows[:group.limit]
		}
		for _, row := range group.rows {
			fresh, err := s.operator.privateNode(ctx, row.ID, s.operator.Profile.RegistryRoot, "process-capability")
			if err != nil {
				return nil, err
			}
			if group.name == "active" && fresh.Status != "active" || group.name == "negative" && fresh.Status != "failed" && fresh.Status != "retired" {
				continue
			}
			cap, err := s.operator.capability(fresh)
			if err != nil {
				continue
			}
			destination := group.name
			rejected, err := s.operator.rejection(ctx, cap)
			if err != nil {
				return nil, err
			}
			if rejected {
				destination = "negative"
			}
			if destination == "active" {
				_, confirmed, proofErr := s.operator.publicationProof(ctx, cap)
				if proofErr != nil {
					return nil, proofErr
				}
				if !confirmed {
					continue
				}
			}
			if destination == "negative" && len(result["negative"].([]Capability)) >= 3 {
				continue
			}

			positiveID, positive, err := s.operator.positiveExperience(ctx, cap)
			if err != nil {
				return nil, err
			}
			seen := map[int64]bool{}
			if positiveID > 0 {
				cap.Feedback = append(cap.Feedback, positive)
				seen[positiveID] = true
			}
			feedback, err := s.operator.Store.TaskRecords(ctx, "process-feedback", s.operator.Profile.ControlRoot, cap.DescriptorID, 3)
			if err != nil {
				return nil, err
			}
			for _, record := range feedback {
				if seen[record.ID] || len(cap.Feedback) == 3 {
					continue
				}
				seen[record.ID] = true
				if record.RootNodeID != s.operator.Profile.ControlRoot || record.OwnerID != s.operator.Profile.PrincipalID || record.Access != 0 || record.Type != "process-feedback" {
					continue
				}
				var evidence processFeedback
				if decode(record.Content, &evidence) == nil && s.operator.validFeedback(cap, evidence) && !evidence.Accepted && len(evidence.Comment) <= 1024 {
					cap.Feedback = append(cap.Feedback, FeedbackEvidence{Accepted: evidence.Accepted, Comment: evidence.Comment})
				}
			}
			list := result[destination].([]Capability)
			result[destination] = append(list, cap)
			body, _ := json.Marshal(result)
			if len(body) > 12<<10 {
				result[destination] = list
				result["excludedForBytes"] = result["excludedForBytes"].(int) + 1
				continue
			}
			if destination == "active" {
				s.offered[cap.DescriptorID] = cap
			}
		}
	}
	return result, nil
}

func (o *Operator) capability(n RegistryNode) (Capability, error) {
	var cap Capability
	if len(n.Content) > 2048 || decode(n.Content, &cap) != nil || len(cap.Feedback) != 0 || cap.ContractVersion != o.contract() || cap.DescriptorID != 0 || cap.DescriptorHash != "" || cap.Process.ID <= 0 || len(cap.Process.Hash) != 64 || cap.Generator != o.Profile.Generator || cap.CatalogueHash != hashJSON(o.Profile.Catalogue) || hashJSON(cap.Effects) != hashJSON(effectsForTools(cap.Tools)) {
		return cap, failure("invalid_descriptor", "descriptor contract does not match profile")
	}
	if err := requiredPaths(cap.Parameters, o.contract()); err != nil {
		return cap, failure("invalid_descriptor", "descriptor required paths do not match operator contract")
	}
	cap.DescriptorID = n.ID
	cap.DescriptorHash = Hash(n.Content)
	return cap, nil
}

func (s *taskScope) refuseAfterOutbound() error {
	if s.outbound == nil {
		return nil
	}
	s.controlError = failure("outbound_used", "this task already used its one outbound attempt")
	return s.controlError
}

func (s *taskScope) call(ctx context.Context, args map[string]any) (any, error) {
	if err := s.refuseAfterOutbound(); err != nil {
		return nil, err
	}
	if s.depth != 0 {
		return nil, failure("task_budget", "child depth exceeded")
	}
	o := s.operator
	var request Request
	generator := args["generator"] == true
	var cap Capability
	s.attempt = taskFailure{Stage: "execution"}
	if generator {
		s.attempt.Stage = "generation"
	}
	if generator {
		if len(args) != 1 {
			return nil, failure("tool_input", "generator target is runtime owned")
		}
		if err := s.charge(ctx, "generation"); err != nil {
			return nil, err
		}
		materials, err := o.materials(ctx)
		if err != nil {
			return nil, err
		}
		request = Request{ProcessID: o.Profile.Generator.ID, Arguments: map[string]any{"task": s.arguments()["task"], "parameters": s.arguments()["parameters"], "materials": materials, "failure": s.lastFailure}}
		if o.CallerEnabled() {
			request.Arguments["clarifications"] = s.arguments()["clarifications"]
		}
	} else {
		if len(args) != 1 {
			return nil, failure("tool_input", "child target requires only an offered capability")
		}
		id, valid := nodeID(args["descriptorId"])
		var ok bool
		cap, ok = s.offered[id]
		if !ok {
			cap, ok = s.published[id]
		}
		if !valid || !ok {
			return nil, failure("scope_denied", "child was not offered by this task")
		}
		offered := cap.Process
		s.attempt.Process = &offered

		if rejected, err := o.rejection(ctx, cap); err != nil || rejected {
			return nil, failure("registry_unavailable", "child revision has negative feedback or uncertain rejection evidence")
		}
		if _, confirmed, err := o.publicationProof(ctx, cap); err != nil || !confirmed {
			return nil, failure("registry_unavailable", "child publication is not currently confirmed")
		}

		missing, err := requiredInput(cap.Parameters, s.arguments(), o.contract())
		if err != nil {
			return nil, err
		}
		if missing != "" {
			return needsInput(missing), nil
		}

		if err := s.charge(ctx, "execution"); err != nil {
			return nil, err
		}
		if o.grounded {
			s.grounding = &groundExecution{cap: cap, evidence: groundEvidence{Process: Member{ID: cap.Process.ID, SHA256: cap.Process.Hash}, Execution: s.budget.Executions, Complete: true, Observations: []groundObservation{}}}
		}
		request = Request{ProcessID: cap.Process.ID, Arguments: s.arguments()}
	}
	snapshot, err := Load(ctx, operatorGraph{operator: o}, request)
	if err != nil {
		return nil, err
	}
	pin := o.Profile.Generator
	if !generator {
		pin = Member{ID: cap.Process.ID, SHA256: cap.Process.Hash}
		if hashJSON(snapshotTools(snapshot)) != hashJSON(cap.Tools) {
			return nil, failure("definition_changed", "child inventory differs from descriptor")
		}
		retired, recheckErr := o.recheck(ctx, snapshot)
		if retired {
			if _, err = o.recordRejection(ctx, cap, "Registered tool retired", 0); err != nil {
				return nil, err
			}
			if err = o.changeStatus(ctx, cap.DescriptorID, "failed"); err != nil {
				return nil, err
			}
		}
		if recheckErr != nil {
			return nil, recheckErr
		}
	}
	if snapshot.ID != pin.ID || snapshot.Hash != pin.SHA256 {
		return nil, failure("definition_changed", "child root changed")
	}
	child := *o.Engine
	child.caller = s.caller
	child.Graph = operatorGraph{operator: o}
	child.scope = &taskScope{pin: pin, operator: o, budget: s.budget, depth: 1, caller: s.caller, clarifications: s.clarifications}
	if !generator {
		child.scope.grounding = s.grounding
		_, child.scope.generated = s.published[cap.DescriptorID]
	}
	child.Model = taskModel{Model: o.Engine.Model, profile: o.Profile}
	before := *s.budget
	response := child.Run(ctx, request)
	_, published := s.published[cap.DescriptorID]
	if generator && response.Process.ID > 0 {
		s.attempt.Process = &response.Process
	}
	if !generator {
		s.ran = childExecution{cap: cap, generated: published, tools: codeTools(response.Trace)}
	}
	if child.scope.outbound != nil {
		s.current, s.generated = cap, published
		s.outbound, s.repair = child.scope.outbound, child.scope.repair
		if s.outbound.State != outboundSent {
			s.controlError = child.scope.controlError
			if s.controlError.Code == "needs_authority" {
				s.attempt = taskFailure{}
			}
			return nil, s.controlError
		}
	}
	if !generator && o.grounded && s.grounding != nil && s.grounding.err != nil {
		s.attempt.Step = s.grounding.step
		s.controlError = s.grounding.err
		return nil, s.controlError
	}
	if response.Status != "completed" {
		s.attempt.cause, s.attempt.Step = cmp.Or(s.stopCause(ctx), response.Error), failingStep(response)
	} else if answer, _ := response.Output["answer"].(string); !generator && strings.TrimSpace(answer) == "" {
		s.attempt.cause, s.attempt.Step = failure("invalid_output", "workflow answer is blank"), response.Trace[len(response.Trace)-1].Key
	}
	result := map[string]any{"process": response.Process, "status": response.Status, "output": response.Output, "error": response.Error, "modelCalls": s.budget.ModelCalls - before.ModelCalls}
	if !generator && o.grounded {
		answer, _ := response.Output["answer"].(string)
		s.grounding.answerHash = Hash(answer)
		s.grounding.evidenceHash = hashJSON(s.grounding.evidence)
		s.grounding.contextHash = hashJSON(s.arguments())
		s.grounding.inputHash = hashJSON(jsonValue(s.groundingInput(answer)))
		result["evidence"] = s.grounding.evidence
	}
	resultLimit := 8192
	if generator {
		resultLimit = 20 << 10
	}
	if body, _ := json.Marshal(result); len(body) > resultLimit {
		if o.grounded && !generator {
			return nil, s.groundingFailure("context_bound")
		}
		response.Status = "failed"
		response.Error = failure("context_bound", "child result exceeds bounded operator transport")
		result = map[string]any{"status": "failed", "error": response.Error, "process": response.Process}
		s.attempt.cause = cmp.Or(s.attempt.cause, response.Error)
	}
	if !generator {
		s.current = cap
		s.generated = published
		if response.Status != "completed" && ctx.Err() == nil && (!o.grounded || published && !child.scope.readOutage && !externalFailure(response.Error.Code, s.ran.tools)) {
			_, err = o.recordRejection(ctx, cap, "Observed workflow execution failure", 0)
			if err == nil {
				err = o.changeStatus(ctx, cap.DescriptorID, "failed")
			}
			if err != nil {
				if o.grounded {
					s.controlError = asError(err, "registry_unavailable")
					err = s.controlError
				}
				return nil, err
			}
		}
	}
	return result, nil
}

func externalFailure(code string, tools []taskCodeTool) bool {
	switch code {
	case "model_unavailable", "model_rate_limited", "model_budget_refused", "model_context_exceeded", "model_refused", "graph_unavailable", "script_sandbox_unavailable", "task_budget":
		return true
	}
	return slices.ContainsFunc(tools, func(t taskCodeTool) bool { return t.Outcome == "script_sandbox_unavailable" })
}

func (o *Operator) recheck(ctx context.Context, s *Snapshot) (bool, error) {
	if s.Definition.Version != 2 || hashJSON(s.Definition.Inputs) != hashJSON(o.taskDeclarations()) || hashJSON(s.Definition.Outputs) != hashJSON(map[string]Declaration{"answer": {Type: "string"}}) {
		return false, failure("scope_denied", "child is not a standard v2 task process")
	}
	coded := false
	for _, tool := range s.Tools {
		if tool.Code != 0 {
			coded = true
			continue
		}
		allowed := false
		for _, base := range o.Profile.Catalogue {
			if tool.Version == 2 && tool.Builtin == base.Builtin && tool.Name == base.Name && schemaNarrows(tool.Schema, base.Schema) {
				allowed = true
			}
		}
		if !allowed || tool.Memory != nil {
			return false, failure("scope_denied", "loaded child exceeds catalogue")
		}
	}
	for _, n := range s.Nodes {
		if n.Type == "process-step-code" {
			allowed := false
			for _, member := range o.Profile.Snippets {
				if Hash(n.Content) == member.SHA256 {
					allowed = true
				}
			}
			if !allowed {
				return false, failure("scope_denied", "loaded child has unapproved code")
			}
		}
		coded = coded || n.Type == toolCodeType
	}
	for _, step := range s.Steps {
		if step.Model != "" || !step.Thinking.IsZero() && hashJSON(step.Thinking) != hashJSON(o.Profile.Thinking) {
			return false, failure("scope_denied", "loaded child overrides profile")
		}
	}
	if !coded {
		return false, nil
	}
	return o.recheckCode(ctx, s)
}

func (o *Operator) recheckCode(ctx context.Context, s *Snapshot) (bool, error) {
	registry, err := o.readToolRegistry(ctx)
	if err != nil {
		return false, err
	}
	retired := false
	var refusal error
	deny := func(hash string) {
		refusal = failure("scope_denied", "loaded child exceeds catalogue")
		retired = retired || registry.finallyRetired(hash)
	}
	for _, tool := range s.Tools {
		if tool.Code != 0 && !registry.permits(tool, Hash(tool.source)) {
			deny(Hash(tool.source))
		}
	}
	for _, n := range s.Nodes {
		if n.Type == toolCodeType && !registry.pins(Hash(n.Content)) {
			deny(Hash(n.Content))
		}
	}
	return retired, refusal
}

func codeIdentity(hash string) string { return "python:" + hash }

func effectsForTools(tools []string) []string {
	effects := []string{"inbound"}
	if slices.Contains(tools, "outbound_record") {
		effects = []string{"outbound"}
	}
	for _, tool := range tools {
		if tool == "read_node" || tool == "recall_bounded" {
			return append(effects, "scoped_memory_read")
		}
	}
	return effects
}
func snapshotTools(s *Snapshot) []string {
	tools := []string{}
	for _, tool := range s.Tools {
		identity := tool.Builtin
		if tool.Code != 0 {
			identity = codeIdentity(Hash(tool.source))
		}
		if !slices.Contains(tools, identity) {
			tools = append(tools, identity)
		}
	}
	slices.Sort(tools)
	return tools
}
