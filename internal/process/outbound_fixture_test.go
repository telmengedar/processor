package process

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type receivedRecord struct {
	header http.Header
	body   string
	remote string
}

type testReceiver struct {
	*httptest.Server
	mu   sync.Mutex
	got  []receivedRecord
	seen chan struct{}
}

func newTestReceiver(t *testing.T, answer func(http.ResponseWriter, *http.Request, string)) *testReceiver {
	t.Helper()
	receiver := &testReceiver{seen: make(chan struct{}, 8)}
	receiver.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		receiver.mu.Lock()
		receiver.got = append(receiver.got, receivedRecord{header: r.Header.Clone(), body: string(body), remote: r.RemoteAddr})
		receiver.mu.Unlock()
		receiver.seen <- struct{}{}
		if answer == nil {
			acknowledge(w, r, nil)
			return
		}
		answer(w, r, string(body))
	}))
	t.Cleanup(receiver.Close)
	return receiver
}

func (r *testReceiver) requests() []receivedRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]receivedRecord{}, r.got...)
}

func (r *testReceiver) trustedBy(sender *outboundSender) *outboundSender {
	pool := x509.NewCertPool()
	pool.AddCert(r.Certificate())
	sender.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: pool}
	return sender
}

func acknowledgement(r *http.Request) map[string]any {
	return map[string]any{"operationKey": r.Header.Get("Processor-Operation-Key"), "recordHash": r.Header.Get("Processor-Record-Sha256"), "receiptId": "receipt-1", "status": "appended"}
}

func acknowledge(w http.ResponseWriter, r *http.Request, change func(map[string]any)) {
	answer := acknowledgement(r)
	if change != nil {
		change(answer)
	}
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(answer)
}

func outboundTestTool() Tool {
	return Tool{Version: 2, Name: "append_note", Description: "Append one note", Builtin: "outbound_record", Schema: objectSchema(map[string]Schema{"name": {Type: "string"}}, "name")}
}

func outboundLeaf(sends int) Blueprint {
	inputs := map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}, "clarifications": {Type: "object"}}
	b := Blueprint{Version: 2, Name: "Append a note", Entry: "send0", Inputs: inputs, Outputs: map[string]Declaration{"answer": {Type: "string"}}}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "tool", Type: "process-tool", Name: "append_note", Body: outboundTestTool()})
	for i := range sends {
		key, next := fmt.Sprintf("send%d", i), fmt.Sprintf("send%d", i+1)
		if i == sends-1 {
			next = "finish"
		}
		b.Nodes = append(b.Nodes, DraftNode{Symbol: key, Type: "process-step", Name: key, Body: Step{Version: 2, Key: key, Kind: "action", Input: map[string]any{"name": argument("parameters.name")}, Exports: map[string]any{}}})
		b.Edges = append(b.Edges, DraftEdge{From: "tool", To: key, Role: "tool"}, DraftEdge{From: key, To: next, Default: true})
	}
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"answer": "done"}}})
	return b
}

func scriptlessOperator(thinking completion.Thinking) Blueprint {
	b := Blueprint{Version: 2, Name: "Scriptless operator", Entry: "generate", Inputs: map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}, "clarifications": {Type: "object"}}, Outputs: map[string]Declaration{"outcome": {Type: "string"}, "answer": {Type: "string"}, "explanation": {Type: "string"}}}
	action := func(key, builtin string, input, exports map[string]any, next string) {
		b.Nodes = append(b.Nodes,
			DraftNode{Symbol: key + "_tool", Type: "process-tool", Name: key + "_tool", Body: Tool{Version: 2, Name: key + "_tool", Description: "operator control", Builtin: builtin, Schema: unrestrictedObject()}},
			DraftNode{Symbol: key, Type: "process-step", Name: key, Body: Step{Version: 2, Key: key, Kind: "action", Input: input, Exports: exports}})
		b.Edges = append(b.Edges, DraftEdge{From: key + "_tool", To: key, Role: "tool"}, DraftEdge{From: key, To: next, Default: true})
	}
	action("generate", "call_process", map[string]any{"generator": true}, map[string]any{"proposal": observed("value.output.proposal")}, "publish")
	action("publish", "publish_process", map[string]any{"action": "publish", "proposal": carried("proposal")}, map[string]any{}, "choose")
	b.Nodes = append(b.Nodes,
		DraftNode{Symbol: "choose", Type: "process-step", Name: "choose", Body: Step{Version: 2, Key: "choose", Kind: "judgement", Thinking: thinking, Exports: map[string]any{"selection": selectedResult(), "capability": observed("capability")}}},
		DraftNode{Symbol: "choose_prompt", Type: "process-prompt-template", Name: "choose_prompt", Body: "Choose the published process."},
		DraftNode{Symbol: "choice", Type: "process-tool", Name: "choice", Body: Tool{Version: 2, Name: "choice_submission", Description: "Choose", Builtin: "select", Schema: unrestrictedObject()}},
		DraftNode{Symbol: "pick_tool", Type: "process-tool", Name: "pick_tool", Body: Tool{Version: 2, Name: "execute_selected_tool", Description: "Execute the choice", Builtin: "execute_selected_tool", Schema: unrestrictedObject()}},
		DraftNode{Symbol: "pick", Type: "process-step", Name: "pick", Body: Step{Version: 2, Key: "pick", Kind: "action", Input: map[string]any{"selection": carried("selection"), "capability": carried("capability")}, Exports: map[string]any{"descriptorId": observed("observation.descriptorId")}}})
	b.Edges = append(b.Edges, DraftEdge{From: "choose_prompt", To: "choose", Role: "prompt"}, DraftEdge{From: "choice", To: "choose", Role: "tool"}, DraftEdge{From: "pick_tool", To: "pick", Role: "tool"}, DraftEdge{From: "choose", To: "pick", Default: true}, DraftEdge{From: "pick", To: "execute", Default: true})
	action("execute", "call_process", map[string]any{"descriptorId": carried("descriptorId")}, map[string]any{}, "again")
	action("again", "call_process", map[string]any{"generator": true}, map[string]any{}, "finish")
	b.Nodes = append(b.Nodes, DraftNode{Symbol: "finish", Type: "process-step", Name: "finish", Body: Step{Version: 2, Key: "finish", Kind: "return", Output: map[string]any{"outcome": "needs_input", "answer": "", "explanation": "the operator went on"}}})
	return b
}

func releaseHandbook(t *testing.T, store *operatorFixtureStore, profile *OperatorProfile, contract int, assessment string) {
	t.Helper()
	catalogue, err := json.Marshal(profile.Catalogue)
	if err != nil {
		t.Fatal(err)
	}
	manifest := HandbookManifest{ContractVersion: contract, AssessmentContract: assessment, Implementation: "outbound fixture", Sources: []ArtifactOrigin{{Authority: "fixture", ID: 1, SHA256: Hash("source")}}}
	profile.Documentation = nil
	for _, member := range []struct {
		role, body string
		limit      int
	}{{"authoring", "Outbound fixture handbook.", 8192}, {"tools", string(catalogue), 4096}} {
		id, _ := store.CreateTaskNode(context.Background(), "documentation", member.role, profile.DocumentationRoot, 0)
		_ = store.SetProcessContent(context.Background(), id, member.body)
		profile.Documentation = append(profile.Documentation, HandbookBinding{Role: member.role, ID: id, SHA256: Hash(member.body)})
		manifest.Members = append(manifest.Members, HandbookMember{Role: member.role, Source: ArtifactOrigin{Authority: "fixture", ID: id, SHA256: Hash(member.body)}, MaxBytes: member.limit})
	}
	body, _ := json.Marshal(manifest)
	id, _ := store.CreateTaskNode(context.Background(), "documentation", "manifest", profile.DocumentationRoot, 0)
	_ = store.SetProcessContent(context.Background(), id, string(body))
	profile.LocalManifest = Member{ID: id, SHA256: Hash(string(body))}
	profile.SourceRelease = ArtifactOrigin{Authority: "fixture", ID: 1, SHA256: profile.LocalManifest.SHA256}
}

type outboundSetup struct {
	engine   *Engine
	store    *operatorFixtureStore
	profile  OperatorProfile
	token    string
	contract int
	calls    *int
	receiver *testReceiver
}

func (s outboundSetup) boot() (*Operator, error) {
	operator, err := NewOperator(context.Background(), s.engine, s.store, s.profile, "fixture-credential", s.token)
	if err == nil {
		s.receiver.trustedBy(operator.sender)
	}
	return operator, err
}

func newOutboundSetup(t *testing.T, receiver *testReceiver, contract, sends int) outboundSetup {
	t.Helper()
	store := &operatorFixtureStore{draftGraph: draftGraph{nodes: map[int64]loop.Anchor{}}, owners: map[int64]RegistryNode{}}
	roots := []int64{}
	for _, kind := range []string{"definitions", "registry", "control", "data", "documentation"} {
		id, err := store.CreateTaskNode(context.Background(), kind, kind, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, id)
	}
	profile := OperatorProfile{Realm: store.OperatorRealm(), PrincipalID: 7, DefinitionRoot: roots[0], RegistryRoot: roots[1], ControlRoot: roots[2], DataRoots: []int64{roots[3]}, DocumentationRoot: roots[4], Model: "fixture", Thinking: completion.NamedThinking("medium"), Catalogue: []Tool{outboundTestTool()}, Outbound: &OutboundProfile{Test: OutboundTarget{URL: receiver.URL + "/records", Isolation: "throwaway fixture sink"}}}
	releaseHandbook(t, store, &profile, contract, "")
	generator := GeneratorBlueprint(profile.Thinking)
	if contract == 3 {
		generator = GeneratorBlueprintV3(profile.Thinking)
	}
	control := scriptlessOperator(profile.Thinking)
	if contract != 3 {
		delete(control.Inputs, "clarifications")
	}
	owner := &Operator{Store: store, Profile: profile}
	for i, b := range []Blueprint{control, generator} {
		publication, err := Import(context.Background(), &taskPublisher{operator: owner, allocated: map[int64]bool{}}, b)
		if err != nil {
			t.Fatal(err)
		}
		pin := Member{ID: publication.ProcessID, SHA256: Hash(store.nodes[publication.ProcessID].Content)}
		if i == 0 {
			profile.Operator = pin
		} else {
			profile.Generator = pin
		}
	}
	calls := 0
	model := completionModel(func(_ context.Context, r completion.Request) (completion.Result, error) {
		calls++
		if r.Tools[0].Name == "choice_submission" {
			for id, n := range store.owners {
				if n.Type == "process-capability" && n.Status == "active" {
					return taskSubmission("choice_submission", map[string]any{"descriptorId": id}), nil
				}
			}
			return completion.Result{}, fmt.Errorf("nothing published")
		}
		leaf := outboundLeaf(sends)
		return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Append a note", Examples: []string{}, Parameters: map[string]string{}, Blueprint: &leaf}), nil
	})
	engine := &Engine{Graph: store, Model: model}
	return outboundSetup{engine: engine, store: store, profile: profile, token: "receiver-credential", contract: contract, calls: &calls, receiver: receiver}
}
