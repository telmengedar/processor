package process

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"github.com/telmengedar/processor/internal/completion"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type taskModel struct {
	completion.Model
	profile OperatorProfile
}

func (m taskModel) ModelID() string { return m.profile.Model }
func (m taskModel) Complete(ctx context.Context, r completion.Request) (completion.Result, error) {
	r.Thinking = m.profile.Thinking
	return m.Model.Complete(ctx, r)
}

func NewOperator(ctx context.Context, engine *Engine, store OperatorStore, profile OperatorProfile, token string, outbound OutboundCredentials) (*Operator, error) {
	if engine == nil || engine.Model == nil || store == nil || token == "" || strings.TrimSpace(token) != token || profile.Realm != store.OperatorRealm() || profile.PrincipalID <= 0 || profile.DefinitionRoot <= 0 || profile.RegistryRoot <= 0 || profile.ControlRoot <= 0 || profile.DocumentationRoot <= 0 || profile.Operator.ID <= 0 || profile.Generator.ID <= 0 || len(profile.Operator.SHA256) != 64 || len(profile.Generator.SHA256) != 64 || completion.ModelID(profile.Model).Validate() != nil || profile.Thinking.IsZero() || profile.Thinking.Validate() != nil {
		return nil, failure("invalid_operator_config", "operator profile is incomplete or in another realm")
	}
	principal, err := store.OperatorPrincipal(ctx)
	if err != nil || principal != profile.PrincipalID {
		return nil, failure("invalid_operator_config", "Graph credential principal does not match profile")
	}
	o := &Operator{Engine: engine, Store: store, Profile: profile, gate: make(chan struct{}, 1), tokenDigest: sha256.Sum256([]byte(token))}
	for _, root := range append([]int64{profile.DefinitionRoot, profile.RegistryRoot, profile.ControlRoot, profile.DocumentationRoot}, profile.DataRoots...) {
		n, ok, err := store.OperatorNode(ctx, root)
		if err != nil || !ok || n.OwnerID != profile.PrincipalID || n.Access != 0 {
			return nil, failure("invalid_operator_config", "namespace root is not privately owned by configured principal")
		}
	}
	manifest, err := o.handbookManifest(ctx)
	if err != nil {
		return nil, err
	}
	o.contractVersion = manifest.ContractVersion
	o.grounded = manifest.AssessmentContract == "grounding-v1"
	pins := []Member{profile.Operator, profile.Generator}
	if profile.ToolGenerator != (Member{}) {
		pins = append(pins, profile.ToolGenerator)
	}
	for role, pin := range pins {
		toolAuthor := role == 2
		snapshot, err := Load(ctx, operatorGraph{operator: o}, Request{ProcessID: pin.ID})
		if err != nil || snapshot.Hash != pin.SHA256 || snapshot.Definition.Version != 2 {
			return nil, failure("invalid_operator_config", "system process pin does not match realm")
		}

		if o.grounded && pin == profile.Operator {
			if err := o.validateGrounding(snapshot); err != nil {
				return nil, err
			}
		}
		inputs, outputs := o.taskDeclarations(), snapshot.Definition.Outputs
		switch {
		case toolAuthor:
			inputs["gap"] = Declaration{Type: "object"}
			outputs = map[string]Declaration{"submission": {Type: "object"}}
			o.toolGeneratorLimits = snapshot.Definition
		case pin == profile.Generator:
			inputs["materials"] = Declaration{Type: "object"}
			inputs["failure"] = Declaration{Type: "object"}
		}
		if hashJSON(snapshot.Definition.Inputs) != hashJSON(inputs) || hashJSON(snapshot.Definition.Outputs) != hashJSON(outputs) {
			return nil, failure("invalid_operator_config", "system process signature does not match handbook")
		}
		for _, tool := range snapshot.Tools {
			if tool.Memory != nil || tool.Builtin != "select" && tool.Builtin != "execute_selected_tool" && !(o.CallerEnabled() && !toolAuthor && tool.Builtin == "ask") && !(pin == profile.Operator && (tool.Builtin == "find_process" || tool.Builtin == "publish_process" || tool.Builtin == "call_process")) {
				return nil, failure("invalid_operator_config", "system process exceeds its control-plane role")
			}
		}
		for _, step := range snapshot.Steps {
			if step.Model != "" || step.Kind == "judgement" && hashJSON(step.Thinking) != hashJSON(profile.Thinking) {
				return nil, failure("invalid_operator_config", "reviewed system process differs from bound model profile")
			}
		}
	}

	outboundTools := 0
	for _, tool := range profile.Catalogue {
		outbound := o.CallerEnabled() && tool.Builtin == "outbound_record" && tool.Schema.Type == "object" && tool.Schema.closed()
		if tool.Version != 2 || tool.Memory != nil || tool.Builtin != "select" && tool.Builtin != "read_node" && tool.Builtin != "recall_bounded" && tool.Builtin != "execute_selected_tool" && !(o.CallerEnabled() && tool.Builtin == "ask") && !outbound || tool.Schema.check() != nil {
			return nil, failure("invalid_operator_config", "invalid tool catalogue")
		}
		if outbound {
			outboundTools++
		}
	}
	if err = o.admitOutbound(outboundTools, token, outbound); err != nil {
		return nil, err
	}
	if _, err = o.materials(ctx); err != nil {
		return nil, err
	}
	return o, nil
}

func (o *Operator) admitOutbound(tools int, token string, credentials OutboundCredentials) error {
	section := o.Profile.Outbound
	configured := section != nil
	live := configured && section.Real != nil
	teams := configured && section.Teams != nil
	ownCredential := live && !teams
	if tools > 1 || (tools == 1) != configured || (credentials.Test != "") != configured || (credentials.Real != "") != live || (credentials.Teams != "") != teams || (credentials.Approver != "") != ownCredential || teams && !live {
		return failure("invalid_operator_config", "outbound section, credentials and catalogue tool must be configured together, once")
	}
	if !configured {
		return nil
	}
	seen := map[string]bool{token: true}
	for _, secret := range []string{credentials.Test, credentials.Real, credentials.Approver, credentials.Teams} {
		if secret == "" {
			continue
		}
		if strings.TrimSpace(secret) != secret || strings.ContainsFunc(secret, unicode.IsControl) || seen[secret] {
			return failure("invalid_operator_config", "outbound credential is not admitted")
		}
		seen[secret] = true
	}
	if !admissibleTarget(section.Test.URL, section.Test.Isolation) || live && (!admissibleTarget(section.Real.URL, section.Real.Purpose) || canonicalAddress(section.Real.URL) == canonicalAddress(section.Test.URL)) {
		return failure("invalid_operator_config", "outbound target is not admitted")
	}
	if teams && !admissibleBridge(*section.Teams, o.Profile.Realm) {
		return failure("invalid_operator_config", "approval bridge is not admitted")
	}
	o.sender = newOutboundSender(section.Test.URL, credentials.Test)
	if live {
		o.realSender = newOutboundSender(section.Real.URL, credentials.Real)
	}
	if ownCredential {
		o.approverDigest = sha256.Sum256([]byte(credentials.Approver))
	}
	if teams {
		o.channel = newTeamsApprover(*section.Teams, o.Profile.Realm, credentials.Teams)
	}
	return nil
}

func (o *Operator) Authorized(header string) bool {
	return o != nil && bearerMatches(header, o.tokenDigest)
}

// ApproverAuthorized reports whether the header carries the configured approver credential.
func (o *Operator) ApproverAuthorized(header string) bool {
	return o != nil && bearerMatches(header, o.approverDigest)
}

func bearerMatches(header string, want [32]byte) bool {
	token, ok := strings.CutPrefix(header, "Bearer ")
	digest := sha256.Sum256([]byte(token))
	return ok && subtle.ConstantTimeCompare(digest[:], want[:]) == 1
}

func (o *Operator) acquire(ctx context.Context) bool {
	select {
	case o.gate <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}
func (o *Operator) Run(ctx context.Context, request TaskRequest) TaskResponse {
	return o.run(ctx, request, nil)
}
func (o *Operator) run(ctx context.Context, request TaskRequest, caller *callerTask) TaskResponse {
	started := time.Now()
	result := TaskResponse{Outcome: "failed", Model: o.Profile.Model, Thinking: o.Profile.Thinking}
	if request.Parameters == nil {
		request.Parameters = map[string]any{}
	}
	raw, err := json.Marshal(request)
	if err != nil || len(raw) > 8192 || len(request.Task) > 4096 || !utf8.ValidString(request.Task) || strings.TrimSpace(request.Task) == "" {
		result.Error = failure("invalid_request", "task and parameters exceed the closed task contract")
		return result
	}
	if !o.acquire(ctx) {
		result.Error = failure("process_cancelled", "task cancelled while waiting for profile writer")
		return result
	}
	defer func() { <-o.gate }()
	scope := &taskScope{pin: o.Profile.Operator, operator: o, budget: &TaskUsage{}, request: request, lastFailure: map[string]any{}, offered: map[int64]Capability{}, published: map[int64]Capability{}, drafts: map[string]bool{}}
	engine := *o.Engine
	engine.caller = caller
	scope.caller = caller
	if caller != nil {
		scope.clarifications = caller.clarifications
	}
	engine.Graph = operatorGraph{operator: o}
	engine.scope = scope
	engine.Model = taskModel{Model: o.Engine.Model, profile: o.Profile}
	response := engine.Run(ctx, Request{ProcessID: o.Profile.Operator.ID, Arguments: scope.arguments()})
	if response.Status != "completed" {
		result.Error = response.Error
	} else {
		outcome, _ := response.Output["outcome"].(string)
		answer, _ := response.Output["answer"].(string)
		explanation, _ := response.Output["explanation"].(string)
		if outcome != "answered" && outcome != "missing_capability" && outcome != "needs_authority" && outcome != "needs_input" && outcome != "failed" {
			result.Error = failure("invalid_output", "operator returned an unknown disposition")
		} else if outcome == "answered" && (scope.current.Process.ID == 0 || strings.TrimSpace(answer) == "") {
			result.Error = failure("invalid_output", "operator answer lacks an observed child revision")
		} else {
			result.Outcome = outcome
			result.Answer = answer
			result.Explanation = explanation
		}
	}
	if o.grounded {
		if result.Outcome == "answered" && !scope.groundingAccepted(result.Answer) {
			result.Outcome = "failed"
			result.Error = failure("verification_unavailable", "Answer verification was not confirmed.")
		}
		if result.Outcome != "answered" {
			result.Answer = ""
			result.Explanation = ""
			if result.Error != nil {
				result.Error = failure(result.Error.Code, "Answer verification did not complete.")
			}
		}
	}
	result.Outbound = scope.outbound
	if scope.outbound != nil && scope.outbound.State != outboundSent {
		result.Outcome, result.Answer, result.Error = "failed", "", scope.controlError
		if scope.controlError.Code == "needs_authority" {
			result.Outcome, result.Explanation, result.Error = "needs_authority", withheldExplanations["needs_authority"], nil
		}
	}
	if scope.current.Process.ID > 0 {
		result.Process = &scope.current.Process
		result.Generated = scope.generated
		if result.Outcome == "failed" && !o.grounded && scope.controlError == nil && ctx.Err() == nil {
			if err = o.changeStatus(ctx, scope.current.DescriptorID, "failed"); err != nil {
				result.Error = asError(err, "registry_unavailable")
			}
		}
	}
	stopped := scope.stopCause(ctx)
	if stopped != nil || response.Status != "completed" && result.Outcome != "needs_authority" {
		scope.failControl(ctx, response)
	}
	if caller != nil && stopped != nil {
		result.Outcome = "failed"
	}
	result.Repair = scope.repair
	result.Usage = *scope.budget
	result.ElapsedMS = time.Since(started).Milliseconds()
	if result.Outcome == "answered" {
		result.Feedback = "Was this what you wanted?"
	}
	logicalID := rand.Text()
	if caller != nil {
		logicalID = caller.id
	}
	receipt := taskReceipt{Grounding: scope.groundingRecord(), Repair: result.Repair, RunID: logicalID, Principal: o.Profile.PrincipalID, DescriptorID: scope.ran.cap.DescriptorID, DescriptorHash: scope.ran.cap.DescriptorHash, Generated: scope.ran.generated, Outcome: result.Outcome, RequestHash: Hash(string(raw)), AnswerHash: Hash(result.Answer), Usage: result.Usage, ElapsedMS: result.ElapsedMS, Failures: scope.failures, CodeTools: scope.ran.tools, Outbound: result.Outbound}
	if scope.ran.cap.Process.ID > 0 {
		receipt.Process = &scope.ran.cap.Process
	}
	writeContext, cancel := receiptContext(ctx, caller)
	defer cancel()
	id, writeErr := o.writeReceipt(writeContext, receipt, scope.ran.cap.DescriptorID)
	result.RunID = id
	if writeErr != nil {
		if caller != nil {
			result.RunID = 0
			if id > 0 {
				if result.Repair == nil {
					result.Repair = map[string]any{}
				}
				result.Repair["taskReceiptRepairIds"] = []int64{id}
			}
		}
		result.Outcome = "failed"
		if result.Outbound != nil {
			result.Explanation = ""
		}
		if result.Error == nil {
			result.Error = asError(writeErr, "registry_unavailable")
		}
		result.Feedback = ""
	}
	return result
}

func (o *Operator) Feedback(ctx context.Context, request FeedbackRequest) error {
	if request.RunID <= 0 || request.Accepted == nil || len(request.Comment) > 1024 || !utf8.ValidString(request.Comment) {
		return failure("invalid_request", "invalid feedback contract")
	}
	if !o.acquire(ctx) {
		return failure("process_cancelled", "feedback cancelled while waiting")
	}
	defer func() { <-o.gate }()
	node, err := o.privateNode(ctx, request.RunID, o.Profile.ControlRoot, "task-run")
	if err != nil {
		return failure("invalid_request", "task receipt unavailable")
	}
	var receipt taskReceipt
	if decode(node.Content, &receipt) != nil || receipt.Principal != o.Profile.PrincipalID || receipt.Process == nil || receipt.DescriptorID <= 0 {
		return failure("invalid_request", "receipt has no eligible revision")
	}
	descriptor, err := o.privateNode(ctx, receipt.DescriptorID, o.Profile.RegistryRoot, "process-capability")
	if err != nil || Hash(descriptor.Content) != receipt.DescriptorHash {
		return failure("definition_changed", "feedback revision changed")
	}
	cap, err := o.capability(descriptor)
	if err != nil || cap.Process != *receipt.Process {
		return failure("definition_changed", "feedback process changed")
	}
	if !*request.Accepted {
		if _, err = o.recordRejection(ctx, cap, request.Comment, request.RunID); err != nil {
			return err
		}
		if err = o.changeStatus(ctx, receipt.DescriptorID, "failed"); err != nil {
			return err
		}
		return o.withdrawGeneratedTools(ctx, receipt.CodeTools)
	}
	_, err = o.writeRecord(ctx, "process-feedback", positiveName, o.Profile.ControlRoot, o.feedbackBinding(cap, true, request.Comment, request.RunID), []int64{request.RunID, receipt.DescriptorID})
	return err
}
