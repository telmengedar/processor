package process

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/loop"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

func Hash(data string) string { sum := sha256.Sum256([]byte(data)); return hex.EncodeToString(sum[:]) }

func hashJSON(v any) string { b, _ := json.Marshal(v); return Hash(string(b)) }

func TransitionHash(edges []Edge) string {
	rows := make([][]any, 0, len(edges))
	for _, edge := range edges {
		rows = append(rows, []any{edge.Source, edge.Target, edge.Context})
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a[0] != b[0] {
			return a[0].(int64) < b[0].(int64)
		}
		if a[1] != b[1] {
			return a[1].(int64) < b[1].(int64)
		}
		return a[2].(string) < b[2].(string)
	})
	return hashJSON(rows)
}

func transition(edge Edge) (Transition, bool, error) {
	var marker map[string]json.RawMessage
	if json.Unmarshal([]byte(edge.Context), &marker) != nil {
		if strings.Contains(edge.Context, "process-transition") {
			return Transition{}, true, fmt.Errorf("malformed transition")
		}
		return Transition{}, false, nil
	}
	var kind string
	_ = json.Unmarshal(marker["kind"], &kind)
	if kind != "process-transition" {
		return Transition{}, false, nil
	}
	var t Transition
	if err := decode(edge.Context, &t); err != nil {
		return t, true, err
	}
	modes := 0
	if t.Default {
		modes++
	}
	if t.When != nil {
		modes++
	}
	if t.Name != "" {
		modes++
	}
	if edge.LinkType != "Unidirectional" || edge.Source == edge.Target || modes != 1 || t.Name != "" && !pathKey.MatchString(t.Name) {
		return t, true, fmt.Errorf("invalid directed transition")
	}
	if t.When != nil {
		if t.When.Path == "" {
			return t, true, fmt.Errorf("empty predicate path")
		}
		for _, k := range strings.Split(t.When.Path, ".") {
			if !pathKey.MatchString(k) {
				return t, true, fmt.Errorf("invalid predicate path")
			}
		}
		if _, ok := marker["when"]; !ok {
			return t, true, fmt.Errorf("missing predicate")
		}
		var p map[string]json.RawMessage
		_ = json.Unmarshal(marker["when"], &p)
		if _, ok := p["equals"]; !ok {
			return t, true, fmt.Errorf("missing predicate value")
		}
	}
	return t, true, nil
}

func Load(ctx context.Context, g Graph, request Request) (*Snapshot, error) {
	id := request.ProcessID
	if (id > 0) == (strings.TrimSpace(request.Process) != "") || id < 0 {
		return nil, failure("invalid_request", "select exactly one process ID or exact name")
	}
	if request.Process != "" {
		nodes, err := g.FindNodes(ctx, request.Process, "process")
		if err != nil {
			return nil, failure("graph_unavailable", "process lookup failed")
		}
		if len(nodes) != 1 {
			return nil, failure("process_not_unique", "process name must resolve exactly once")
		}
		id = nodes[0].ID
	}
	root, found, err := g.Node(ctx, id, nil)
	if err != nil {
		return nil, failure("graph_unavailable", "process read failed")
	}
	if !found || root.Type != "process" {
		return nil, failure("invalid_definition", "process node missing or wrong type")
	}
	if len(root.Content) > MaxDefinitionBytes {
		return nil, failure("invalid_definition", "process body exceeds definition byte bound")
	}
	s := &Snapshot{ID: id, Name: root.Name, Hash: Hash(root.Content), Steps: map[int64]Step{}, Tools: map[int64]Tool{}, Nodes: map[int64]loop.Anchor{}, Hashes: map[int64]string{}, Edges: map[int64][]Edge{}}
	if err := decode(root.Content, &s.Definition); err != nil {
		if failingField[Definition](root.Content, err) == "contextBytes" {
			return nil, failure("invalid_definition", "contextBytes must be a positive integer")
		}
		return nil, failure("invalid_definition", "invalid process body")
	}
	d := s.Definition
	var options map[string]json.RawMessage
	_ = json.Unmarshal([]byte(root.Content), &options)
	for _, option := range []struct {
		key   string
		value int
	}{{"contextBytes", d.ContextBytes}, {"maxVisits", d.MaxVisits}, {"maxJudgements", d.MaxJudgements}, {"maxDispatches", d.MaxDispatches}} {
		if _, present := options[option.key]; present && option.value == 0 || option.value < 0 {
			return nil, failure("invalid_definition", option.key+" must be a positive integer")
		}
	}
	if d.Version != 2 && (d.MaxVisits != 0 || d.MaxJudgements != 0 || d.MaxDispatches != 0) {
		return nil, failure("invalid_definition", "invalid budget options")
	}
	if d.Version != 2 && d.Exception != 0 {
		return nil, failure("invalid_definition", "exception handler requires v2")
	}
	if (d.Version != 1 && d.Version != 2) || len(d.Members) == 0 || len(d.Inputs) == 0 || len(d.Outputs) == 0 {
		return nil, failure("invalid_definition", "unsupported version or declaration bounds")
	}
	disclosed := false
	for i, decls := range []map[string]Declaration{d.Inputs, d.Outputs} {
		for _, key := range slices.Sorted(maps.Keys(decls)) {
			decl := decls[key]
			if !pathKey.MatchString(key) {
				return nil, failure("invalid_definition", "invalid argument key").declaring(key)
			}
			if decl.Disclose {
				if i == 0 || d.Version != 2 || decl.Type != "object" || disclosed {
					return nil, failure("invalid_definition", "disclosure requires a single v2 object output").declaring(key)
				}
				disclosed = true
			}
			if decl.Type == "nodeRef" {
				if strings.TrimSpace(decl.NodeType) == "" {
					return nil, failure("invalid_definition", "node reference requires node type").declaring(key)
				}
			} else if decl.NodeType != "" || !(decl.Type == "string" || decl.Type == "number" || decl.Type == "integer" || decl.Type == "boolean" || decl.Type == "object" || decl.Type == "array") {
				return nil, failure("invalid_definition", "unsupported declaration").declaring(key)
			}
		}
	}
	total := len(root.Content)
	for _, member := range d.Members {
		if member.ID <= 0 || member.ID == id || s.Hashes[member.ID] != "" {
			return nil, failure("invalid_definition", "duplicate or invalid member")
		}
		node, ok, err := g.Node(ctx, member.ID, nil)
		if err != nil {
			return nil, failure("graph_unavailable", "member read failed")
		}
		if !ok || Hash(node.Content) != member.SHA256 {
			return nil, failure("definition_changed", "member content does not match publication")
		}
		total += len(node.Content)
		if total > MaxDefinitionBytes {
			return nil, failure("invalid_definition", "definition byte bound exceeded")
		}
		s.Nodes[member.ID] = node
		s.Hashes[member.ID] = member.SHA256
		refuse := func(message, field string) *Error {
			return failure("invalid_definition", message).at(member.ID, field)
		}
		switch node.Type {
		case "process-step":
			var step Step
			err := decode(node.Content, &step)
			if err != nil || step.Version != d.Version || !pathKey.MatchString(step.Key) {
				return nil, refuse("invalid step", failingField[Step](node.Content, err))
			}
			var fields map[string]json.RawMessage
			_ = json.Unmarshal([]byte(node.Content), &fields)
			for key, raw := range fields {
				if (strings.EqualFold(key, "temperature") || strings.EqualFold(key, "frequencyPenalty")) && strings.TrimSpace(string(raw)) == "null" {
					field := canonicalField[Step](key)
					return nil, refuse(field+" must be a finite number", field)
				}
				if strings.EqualFold(key, "maxOutputTokens") && strings.TrimSpace(string(raw)) == "null" {
					return nil, refuse("maxOutputTokens must be a positive integer", "maxOutputTokens")
				}
				if !strings.EqualFold(key, "noAnswerRetry") {
					continue
				}
				var policy map[string]json.RawMessage
				_ = json.Unmarshal(raw, &policy)
				if policy == nil {
					return nil, refuse("noAnswerRetry must be an object", "noAnswerRetry")
				}
				for name, value := range policy {
					if (strings.EqualFold(name, "temperature") || strings.EqualFold(name, "frequencyPenalty")) && strings.TrimSpace(string(value)) == "null" {
						return nil, refuse("noAnswerRetry."+name+" must be a finite number", "noAnswerRetry")
					}
				}
			}
			s.Steps[member.ID] = step
		case "process-tool":
			var tool Tool
			err := decode(node.Content, &tool)
			if err != nil || tool.Version != d.Version || !pathKey.MatchString(tool.Name) || strings.TrimSpace(tool.Description) == "" || tool.Schema.Type != "object" || tool.Schema.check() != nil || tool.Builtin == "" && tool.Code == 0 || d.Version == 1 && tool.Memory != nil {
				return nil, refuse("invalid tool", failingField[Tool](node.Content, err))
			}
			if tool.Builtin != "" && tool.Code != 0 {
				return nil, refuse("a tool takes a builtin or code, not both", "code")
			}
			switch tool.Builtin {
			case "":
				if d.Version != 2 || tool.Memory != nil || tool.GraphRead != nil || tool.GraphWrite != nil {
					return nil, refuse("code requires v2 and no builtin scope", "code")
				}
			case "read_node", "recall", "select", "execute_selected_tool":
			case "find_process", "publish_process", "call_process":
				if d.Version != 2 {
					return nil, refuse("operator tool requires v2", "")
				}
			case "ask":
				if d.Version != 2 || hashJSON(tool.Schema) != hashJSON(AskTool().Schema) {
					return nil, refuse("ask requires the v2 closed question schema", "")
				}
			case "outbound_record":
				if d.Version != 2 {
					return nil, refuse("outbound record requires v2", "")
				}
			case "recall_bounded":
				if d.Version != 2 {
					return nil, refuse("bounded recall requires v2", "")
				}
			case "graphList":
				if d.Version != 2 || tool.GraphRead == nil || !tool.GraphRead.Validate() || tool.Memory != nil || tool.GraphWrite != nil {
					return nil, refuse("graphList requires v2 authored read scope", "graphRead")
				}
			case "graphApply":
				if d.Version != 2 || tool.GraphWrite == nil || tool.GraphWrite.Validate() != nil || tool.Memory != nil {
					return nil, refuse("graphApply requires v2 authored graph scope", "graphWrite")
				}
			case "memorize":
				if d.Version != 2 || tool.Memory == nil {
					return nil, refuse("memorize requires v2 authored placement", "memory")
				}
			default:
				return nil, refuse("unknown builtin", "builtin")
			}
			s.Tools[member.ID] = tool
		case "process-step-code":
			if d.Version != 2 || strings.TrimSpace(node.Content) == "" {
				return nil, refuse("invalid step source", "")
			}
		case "process-tool-code":
			if d.Version != 2 || strings.TrimSpace(node.Content) == "" || !utf8.ValidString(node.Content) {
				return nil, refuse("invalid tool source", "")
			}
		case "process-prompt-template":
			if d.Version != 2 {
				return nil, refuse("template requires v2", "")
			}
			if _, err := templatePaths(node.Content); err != nil {
				return nil, refuse("invalid prompt template", "")
			}
		}
	}
	if _, ok := s.Steps[d.Entry]; !ok {
		return nil, failure("invalid_definition", "entry step missing")
	}
	keys := map[string]bool{}
	for _, id := range inMemberOrder(d, s.Steps) {
		step := s.Steps[id]
		if keys[step.Key] {
			return nil, failure("invalid_definition", "duplicate step key").at(id, "key")
		}
		keys[step.Key] = true
	}
	var edges []Edge
	pairs := map[[2]int64]bool{}
	if d.Version == 2 {
		refs, err := resolveReferences(ctx, g, s)
		if err != nil {
			return nil, err
		}
		s.References = refs
		edges = append(edges, refs...)
		for _, edge := range refs {
			pairs[[2]int64{min(edge.Source, edge.Target), max(edge.Source, edge.Target)}] = true
			total += len(edge.Context)
		}
		if total > MaxDefinitionBytes {
			return nil, failure("invalid_definition", "reference bounds exceeded")
		}
	}
	for _, id := range inMemberOrder(d, s.Steps) {
		step := s.Steps[id]
		if err := validateStep(step, s, keys); err != nil {
			return nil, located(failure("invalid_definition", err.Error()), id, err)
		}
		links, err := g.Links(ctx, id)
		if err != nil {
			return nil, failure("graph_unavailable", "transition read failed")
		}
		for _, edge := range links {
			_, relevant, err := transition(edge)
			if err != nil {
				return nil, failure("invalid_definition", err.Error()).at(id, "")
			}
			if !relevant || edge.Source != id {
				continue
			}
			if _, ok := s.Steps[edge.Target]; !ok || edge.Target == d.Exception {
				return nil, failure("invalid_definition", "transition target outside member steps").at(id, "")
			}
			pair := [2]int64{min(edge.Source, edge.Target), max(edge.Source, edge.Target)}
			if pairs[pair] {
				return nil, failure("invalid_definition", "parallel or opposing transitions").at(id, "")
			}
			pairs[pair] = true
			edges = append(edges, edge)
			s.Edges[id] = append(s.Edges[id], edge)
			total += len(edge.Context)
			if total > MaxDefinitionBytes {
				return nil, failure("invalid_definition", "transition bounds exceeded")
			}
		}
	}
	if TransitionHash(edges) != d.TransitionsSHA256 {
		return nil, failure("definition_changed", "transition digest differs")
	}
	for _, id := range inMemberOrder(d, s.Steps) {
		step := s.Steps[id]
		defaults := 0
		names := map[string]bool{}
		for _, edge := range s.Edges[id] {
			t, _, _ := transition(edge)
			if t.Name != "" {
				if names[t.Name] {
					return nil, failure("invalid_definition", "duplicate edge name").at(id, "")
				}
				names[t.Name] = true
			}
			if step.codeID != 0 && t.When != nil || step.codeID == 0 && t.Name != "" {
				return nil, failure("invalid_definition", "transition incompatible with step logic").at(id, "")
			}
			if t.Default {
				defaults++
			}
		}
		if defaults > 1 || step.Kind == "return" && len(s.Edges[id]) > 0 || step.Kind != "return" && step.codeID == 0 && len(s.Edges[id]) == 0 {
			return nil, failure("invalid_definition", "invalid outgoing transitions").at(id, "")
		}
	}
	seen := map[int64]bool{}
	var walk func(int64)
	walk = func(id int64) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, edge := range s.Edges[id] {
			walk(edge.Target)
		}
	}
	if d.Exception != 0 {
		handler, ok := s.Steps[d.Exception]
		if !ok || d.Exception == d.Entry || handler.Kind != "return" && handler.Kind != "code" || len(s.Edges[d.Exception]) != 0 {
			return nil, failure("invalid_definition", "invalid exception step")
		}
		walk(d.Exception)
	}
	walk(d.Entry)
	for _, id := range inMemberOrder(d, s.Steps) {
		if !seen[id] {
			return nil, failure("invalid_definition", "unreachable member step: the entry step does not lead to it: "+s.Steps[d.Entry].Key).at(id, "")
		}
	}
	return s, nil
}

func validateSampling(step Step) error {
	if step.Temperature != nil && *step.Temperature < 0 {
		return fmt.Errorf("temperature must be at least 0")
	}
	if (step.Temperature != nil || step.FrequencyPenalty != nil) && step.Kind != "judgement" {
		return fmt.Errorf("temperature and frequencyPenalty require a judgement")
	}
	if step.MaxOutputTokens != nil && step.Kind != "judgement" {
		return inField("maxOutputTokens", fmt.Errorf("maxOutputTokens requires a judgement"))
	}
	if step.MaxOutputTokens != nil && *step.MaxOutputTokens <= 0 {
		return inField("maxOutputTokens", fmt.Errorf("maxOutputTokens must be a positive integer"))
	}
	return nil
}

func validateStep(step Step, s *Snapshot, keys map[string]bool) error {
	if retry := step.NoAnswerRetry; retry != nil {
		var reason string
		switch {
		case step.Kind != "judgement":
			reason = "noAnswerRetry requires a judgement"
		case retry.Attempts <= 0:
			reason = "noAnswerRetry.attempts must be a positive integer"
		case retry.Temperature == nil && retry.FrequencyPenalty == nil && retry.Thinking.IsZero():
			reason = "noAnswerRetry requires at least one sampling or thinking override"
		case retry.Temperature != nil && *retry.Temperature < 0:
			reason = "noAnswerRetry.temperature must be at least 0"
		}
		if reason != "" {
			return inField("noAnswerRetry", fmt.Errorf("%s", reason))
		}
		if err := retry.Thinking.Validate(); err != nil {
			return inField("noAnswerRetry", err)
		}
	}

	if err := validateSampling(step); err != nil {
		return err
	}
	if s.Definition.Version == 2 {
		return validateStepV2(step, s)
	}
	if step.Model != "" {
		return fmt.Errorf("v1 does not support model selection")
	}
	if !step.Thinking.IsZero() {
		return fmt.Errorf("v1 does not support thinking")
	}
	if step.Exports != nil {
		return fmt.Errorf("v1 does not support exports")
	}
	contextKeys := map[string]bool{"input": true}
	for _, site := range BindingSites(step) {
		if site.Field == "context" {
			c := site.item
			if contextKeys[c.Key] {
				return fmt.Errorf("duplicate or reserved context key")
			}
			contextKeys[c.Key] = true
			if !pathKey.MatchString(c.Key) || c.Node > 0 && c.Value != nil {
				return fmt.Errorf("invalid context binding")
			}
			if c.ToolResult && c.Node > 0 {
				return fmt.Errorf("tool round must bind observed state")
			}
			if c.Node > 0 {
				if _, ok := s.Nodes[c.Node]; !ok {
					return fmt.Errorf("undeclared context node")
				}
			}
		}
		if err := checkBinding(site.Value, s.Definition.Inputs, keys); err != nil {
			return err
		}
	}
	switch step.Kind {
	case "action":
		if step.Tool <= 0 || step.Prompt != "" || step.Output != nil || len(step.Tools) > 0 || len(step.Context) > 0 {
			return fmt.Errorf("invalid action step")
		}
		if _, ok := s.Tools[step.Tool]; !ok {
			return fmt.Errorf("missing action tool")
		}
	case "judgement":
		if strings.TrimSpace(step.Prompt) == "" || step.Tool != 0 || step.Output != nil {
			return fmt.Errorf("invalid judgement step")
		}
		names := map[string]bool{}
		for _, id := range step.Tools {
			tool, ok := s.Tools[id]
			if !ok || tool.Builtin == "execute_selected_tool" || names[tool.Name] {
				return fmt.Errorf("invalid judgement allowlist")
			}
			names[tool.Name] = true
		}
	case "return":
		if step.Output == nil || step.Tool != 0 || step.Prompt != "" || len(step.Tools) > 0 || step.Input != nil || len(step.Context) > 0 {
			return fmt.Errorf("invalid return step")
		}
	default:
		return fmt.Errorf("unsupported step kind")
	}
	return nil
}
