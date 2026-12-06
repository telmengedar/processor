package process

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

// Replays the selected proposal/interface observed in private live151255/151259,
// not the unretained provider prompt or a claim about the model's useful answer.
func TestRequiredPathsUseCanonicalChildEnvelope(t *testing.T) {
	task := "Summarize this supplied release note in one sentence, preserving its dates."
	parameters := map[string]any{"text": "The Observatory opens on 15 March 2030. Its public launch includes a free telescope workshop. Registration closes on 10 March 2030."}
	var childInput any
	operator, _, calls := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 {
			var wire map[string]any
			if err := json.Unmarshal([]byte(r.Messages[1].Content), &wire); err != nil {
				t.Fatal(err)
			}
			childInput = wire["input"]
		} else if r.Tools[0].Name == "workflow_submission" {
			return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Summarize supplied release notes", Examples: []string{}, Parameters: map[string]string{"task": "Instruction", "parameters": "Object containing text"}, Blueprint: ptrBlueprint(generatedFixtureBlueprint())}), true
		}
		return completion.Result{}, false
	})
	result := operator.Run(context.Background(), TaskRequest{Task: task, Parameters: parameters})
	if result.Outcome != "answered" || result.Usage.Executions != 1 || *calls != 5 || hashJSON(childInput) != hashJSON(map[string]any{"task": task, "parameters": parameters}) {
		t.Fatalf("captured complete envelope did not reach child unchanged: result=%+v calls=%d child=%v", result, *calls, childInput)
	}
}

func requiredProposal(paths map[string]string) Proposal {
	return Proposal{Outcome: "propose", TaskClass: "Summarize supplied release notes", Examples: []string{}, Parameters: paths, Blueprint: ptrBlueprint(generatedFixtureBlueprint())}
}

func TestRequiredWholeParametersNormalizesAbsentMap(t *testing.T) {
	var childInput any
	o, _, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) == 0 {
			var wire map[string]any
			if err := json.Unmarshal([]byte(r.Messages[1].Content), &wire); err != nil {
				t.Fatal(err)
			}
			childInput = wire["input"]
		} else if r.Tools[0].Name == "workflow_submission" {
			return taskSubmission("workflow_submission", requiredProposal(map[string]string{"task": "Instruction", "parameters": "Caller data object"})), true
		}
		return completion.Result{}, false
	})
	result := o.Run(context.Background(), TaskRequest{Task: "Summarize"})
	if result.Outcome != "answered" || result.Usage.Executions != 1 || hashJSON(childInput) != hashJSON(map[string]any{"task": "Summarize", "parameters": map[string]any{}}) {
		t.Fatalf("absent map did not normalize to canonical object: %+v input=%v", result, childInput)
	}
}

func TestRequiredNestedDataBeforePublicationAndReuse(t *testing.T) {
	o, store, calls := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			return taskSubmission("workflow_submission", requiredProposal(map[string]string{"parameters.text": "Supplied text"})), true
		}
		return completion.Result{}, false
	})
	before := store.creates
	missing := o.Run(context.Background(), TaskRequest{Task: "Summarize supplied text"})
	if missing.Outcome != "needs_input" || !strings.Contains(missing.Explanation, "parameters.text") || missing.Usage.Executions != 0 || *calls != 3 || store.creates != before+1 {
		t.Fatalf("missing data published or executed before asking: %+v calls=%d allocations=%d", missing, *calls, store.creates-before)
	}
	for _, n := range store.owners {
		if n.Type == "process" && n.RootNodeID == o.Profile.DefinitionRoot && n.ID != o.Profile.Operator.ID && n.ID != o.Profile.Generator.ID || n.Type == "process-capability" || n.Type == "process-publication" {
			t.Fatal("missing data left a real publication", n.ID, n.Type)
		}
	}
	complete := o.Run(context.Background(), TaskRequest{Task: "Summarize supplied text", Parameters: map[string]any{"text": "A public document"}})
	if complete.Outcome != "answered" || complete.Process == nil {
		t.Fatal("complete request did not publish and run", complete)
	}
	capabilities, err := activeCapabilities(t, o)
	if err != nil || len(capabilities) != 1 {
		t.Fatal(capabilities, err)
	}
	cap := capabilities[0]
	descriptorBefore := store.nodes[cap.DescriptorID].Content
	before, callCount := store.creates, *calls
	again := o.Run(context.Background(), TaskRequest{Task: "Give me the gist"})
	if again.Outcome != "needs_input" || again.Usage.Executions != 0 || *calls != callCount+2 || store.creates != before+1 || store.nodes[cap.DescriptorID].Content != descriptorBefore || store.owners[cap.DescriptorID].Status != "active" {
		t.Fatalf("missing reuse data changed/executed the revision: %+v", again)
	}
	for _, n := range store.owners {
		if n.Type == "process-feedback" {
			t.Fatal("missing caller input retired reusable workflow")
		}
	}
	resumed := o.Run(context.Background(), TaskRequest{Task: "Give me the gist", Parameters: map[string]any{"text": "Now supplied"}})
	if resumed.Outcome != "answered" || resumed.Generated || resumed.Process == nil || *resumed.Process != *complete.Process || resumed.Usage.ModelCalls != 3 {
		t.Fatal("supplied data did not reuse unchanged revision", resumed)
	}
}

func TestRequiredFalsyLeafIsPresent(t *testing.T) {
	for name, value := range map[string]any{"false": false, "zero": 0, "empty": "", "null": nil, "object": map[string]any{}, "array": []any{}} {
		t.Run(name, func(t *testing.T) {
			var childInput any
			o, _, _ := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
				if len(r.Tools) == 0 {
					var wire map[string]any
					if err := json.Unmarshal([]byte(r.Messages[1].Content), &wire); err != nil {
						t.Fatal(err)
					}
					childInput = wire["input"]
				} else if r.Tools[0].Name == "workflow_submission" {
					return taskSubmission("workflow_submission", requiredProposal(map[string]string{"parameters.value": "Present leaf"})), true
				}
				return completion.Result{}, false
			})
			parameters := map[string]any{"value": value}
			result := o.Run(context.Background(), TaskRequest{Task: "Summarize", Parameters: parameters})
			if result.Outcome != "answered" || result.Usage.Executions != 1 || hashJSON(childInput) != hashJSON(map[string]any{"task": "Summarize", "parameters": parameters}) {
				t.Fatalf("falsy leaf did not reach actual child unchanged: %+v input=%v", result, childInput)
			}
		})
	}
	for _, value := range []any{nil, false, 0, "", []any{}} {
		missing, err := requiredInput(map[string]string{"parameters.document.title": "Title"}, map[string]any{"task": "Summarize", "parameters": map[string]any{"document": value}})
		if missing != "" || err == nil || asError(err, "").Code != "invalid_argument_shape" {
			t.Fatalf("non-object intermediate confused with missing: value=%v missing=%s error=%v", value, missing, err)
		}
	}
}

func TestR2PinnedReleaseAndOrdinaryProcessCompatibility(t *testing.T) {
	manifest, err := os.ReadFile("testdata/handbook-r2/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	guide, err := os.ReadFile("testdata/handbook-r2/authoring.txt")
	if err != nil {
		t.Fatal(err)
	}
	tools, err := os.ReadFile("testdata/handbook-r2/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	if Hash(string(manifest)) != "014f285c1945a60ddd51a35d37dbdd1b615f338b4810fbe07071f31c6b8e8f53" || Hash(string(guide)) != "8fd275942c9f72ae987a9d6b70671f4f6975b48e2085fe20c852335ab5ca48cf" || Hash(string(tools)) != "7b47b1d886fabfd044826c83cfabaa8fdabd688372537094359203ed345d23e2" {
		t.Fatal("approved R2 fixture bytes changed")
	}
	requestBytes := 0
	o, store, calls := operatorFixture(t, func(r completion.Request) (completion.Result, bool) {
		if len(r.Tools) > 0 && r.Tools[0].Name == "workflow_submission" {
			var wire struct {
				Input struct {
					Materials struct {
						Guide string `json:"guide"`
					} `json:"materials"`
				} `json:"input"`
			}
			if err := json.Unmarshal([]byte(r.Messages[1].Content), &wire); err != nil || wire.Input.Materials.Guide != string(guide) {
				t.Fatal("provider did not receive exact approved R2 guide", err)
			}
			b, _ := json.Marshal(r)
			requestBytes = len(b)
			return taskSubmission("workflow_submission", requiredProposal(map[string]string{"task": "Instruction", "parameters": "Data", "parameters.text": "Text"})), true
		}
		return completion.Result{}, false
	})
	profile := o.Profile
	if decode(string(tools), &profile.Catalogue) != nil {
		t.Fatal("approved tools fixture")
	}
	profile.Documentation = nil
	for role, body := range map[string][]byte{"authoring": guide, "tools": tools, "manifest": manifest} {
		id, _ := store.CreateTaskNode(context.Background(), "documentation", "Approved R2 "+role, profile.DocumentationRoot, 0)
		_ = store.SetProcessContent(context.Background(), id, string(body))
		if role == "manifest" {
			profile.LocalManifest = Member{ID: id, SHA256: Hash(string(body))}
		} else {
			profile.Documentation = append(profile.Documentation, HandbookBinding{Role: role, ID: id, SHA256: Hash(string(body))})
		}
	}
	profile.SourceRelease = ArtifactOrigin{Authority: "divoid-shared-online", ID: 39135, SHA256: Hash(string(manifest))}
	o, err = NewOperator(context.Background(), o.Engine, store, profile, "fixture-credential")
	if err != nil {
		t.Fatal("exact R2 profile failed", err)
	}
	request := TaskRequest{Task: strings.Repeat("x", 3900), Parameters: map[string]any{"text": strings.Repeat("y", 4000)}}
	raw, _ := json.Marshal(request)
	result := o.Run(context.Background(), request)
	if result.Outcome != "answered" || *calls != 5 || requestBytes == 0 || requestBytes > MaxContextBytes {
		t.Fatalf("full R2 context failed: %+v calls=%d fullProviderRequestBytes=%d", result, *calls, requestBytes)
	}
	t.Logf("approved guide=%dB tools=%dB task=%dB full provider request representation=%dB calls=%d", len(guide), len(tools), len(raw), requestBytes, *calls)
	// An ordinary process still uses the native argument envelope and definition
	// version; operator required metadata grants it no additional privileges.
	ordinary := o.Engine.Run(context.Background(), Request{ProcessID: result.Process.ID, Arguments: map[string]any{"task": "Ordinary caller", "parameters": map[string]any{}}})
	if ordinary.Status != "completed" || ordinary.Process.Hash != result.Process.Hash {
		t.Fatal("ordinary process API/identity changed", ordinary)
	}
}

func TestNestedReservedKeysRemainData(t *testing.T) {
	parameters := map[string]any{"task": "Inner task", "parameters": map[string]any{"text": "Inner nested text"}, "principalId": 999, "approval": true}
	scope := &taskScope{request: TaskRequest{Task: "Outer task", Parameters: parameters}}
	arguments := scope.arguments()
	if missing, err := requiredInput(map[string]string{"task": "Outer task", "parameters.task": "Inner task", "parameters.parameters.text": "Nested text", "parameters.principalId": "Data only", "parameters.approval": "Data only"}, arguments); missing != "" || err != nil {
		t.Fatal(missing, err)
	}
	if len(arguments) != 2 || arguments["task"] != "Outer task" || hashJSON(arguments["parameters"]) != hashJSON(parameters) {
		t.Fatal("inner data changed canonical envelope", arguments)
	}
	arguments["sentinel"] = true
	if scope.arguments()["sentinel"] != true {
		t.Fatal("preflight and execution rebuilt different argument objects")
	}
}

func TestRequiredPathContractVersionAndNamespace(t *testing.T) {
	for _, path := range []string{"", "text", "unknown.text", "task.foo", "parameters..text", "parameters.0", "parameters[0]", ".parameters", "parameters.text.", "parameters.a b"} {
		t.Run(path, func(t *testing.T) {
			o, store, calls := operatorFixture(t, nil)
			scope := newTaskScope(o)
			before := store.creates
			_, err := scope.publish(context.Background(), map[string]any{"action": "publish", "proposal": jsonValue(requiredProposal(map[string]string{path: "Invalid path"}))})
			if err == nil || asError(err, "").Code != "invalid_proposal" || store.creates != before || *calls != 0 {
				t.Fatal("invalid contract reached publication/execution", err)
			}
		})
	}
	for _, path := range []string{"task", "parameters", "parameters.text", "parameters.document.title", "parameters.parameters", "parameters.a-b", "parameters._value"} {
		if _, err := requiredPath(path); err != nil {
			t.Fatal("valid native grammar rejected", path, err)
		}
	}
	o, store, _ := operatorFixture(t, nil)
	cap, _, err := publishLifecycle(t, o)
	if err != nil || cap.ContractVersion != 2 {
		t.Fatal("server did not author contract2 descriptor", cap, err)
	}
	old := store.owners[cap.DescriptorID]
	old.Anchor = store.nodes[cap.DescriptorID]
	var prior Capability
	if decode(old.Content, &prior) != nil {
		t.Fatal("published descriptor fixture")
	}
	prior.ContractVersion = 1
	priorBody, _ := json.Marshal(prior)
	old.Content = string(priorBody)
	if _, err := o.capability(old); err == nil {
		t.Fatal("contract1 descriptor was silently reinterpreted")
	}
	manifest := store.nodes[o.Profile.LocalManifest.ID]
	var body HandbookManifest
	if decode(manifest.Content, &body) != nil {
		t.Fatal("fixture manifest")
	}
	body.ContractVersion = 1
	raw, _ := json.Marshal(body)
	manifest.Content = string(raw)
	store.nodes[manifest.ID] = manifest
	o.Profile.LocalManifest.SHA256 = Hash(manifest.Content)
	o.Profile.SourceRelease.SHA256 = Hash(manifest.Content)
	if _, err := NewOperator(context.Background(), o.Engine, store, o.Profile, "fixture-credential"); err == nil {
		t.Fatal("contract1 profile was silently reinterpreted")
	}
}

func TestRequiredShapeAndArgumentBindingPreflight(t *testing.T) {
	o, store, calls := operatorFixture(t, nil)
	scope := newTaskScope(o)
	scope.request.Parameters = map[string]any{"document": "not an object"}
	before := store.creates
	_, err := scope.publish(context.Background(), map[string]any{"action": "publish", "proposal": jsonValue(requiredProposal(map[string]string{"parameters.document.title": "Title"}))})
	if err == nil || asError(err, "").Code != "invalid_argument_shape" || store.creates != before || *calls != 0 {
		t.Fatal("shape mismatch reached publication or became missing", err)
	}
	proposal := requiredProposal(map[string]string{})
	proposal.Blueprint.Nodes[0].Body.(map[string]any)["input"] = map[string]any{"bad": argument("task.foo")}
	_, err = newTaskScope(o).publish(context.Background(), map[string]any{"action": "publish", "proposal": jsonValue(proposal)})
	if err == nil || store.creates != before {
		t.Fatal("impossible argument binding was published", err)
	}
	proposal = requiredProposal(map[string]string{})
	proposal.Blueprint.Nodes[0].Body.(map[string]any)["context"] = []any{map[string]any{"key": "bad", "value": argument("task.foo"), "required": true}}
	if _, _, err = o.admit(context.Background(), *proposal.Blueprint); err == nil {
		t.Fatal("impossible argument context was admitted")
	}
	proposal = requiredProposal(map[string]string{})
	proposal.Blueprint.Nodes[0].Body.(map[string]any)["input"] = map[string]any{"optional": argument("parameters.optional")}
	if _, _, err = o.admit(context.Background(), *proposal.Blueprint); err != nil {
		t.Fatal("optional branch binding was rejected before runtime", err)
	}
}
