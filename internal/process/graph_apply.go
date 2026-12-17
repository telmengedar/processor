package process

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

type GraphIdentity struct {
	Root int64  `json:"root"`
	Type string `json:"type"`
	Key  string `json:"key"`
}

type GraphWriteScope struct {
	Root  int64    `json:"root"`
	Types []string `json:"types"`
}

type GraphNode struct {
	Ref           string `json:"ref"`
	Type          string `json:"type"`
	Key           string `json:"key"`
	Name          string `json:"name"`
	Content       string `json:"content"`
	SkipEmbedding bool   `json:"skipEmbedding"`
}

type GraphLookup struct {
	Ref  string `json:"ref"`
	Type string `json:"type"`
	Key  string `json:"key"`
}

type GraphEdge struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	LinkType string `json:"linkType"`
	Context  string `json:"context"
 "encoding/json"`
}

type GraphReplacement struct {
	Source  string `json:"source"`
	Context string `json:"context"
 "encoding/json"`
	Target *string `json:"target"`
}

type GraphDeletion struct {
	Ref                 string `json:"ref"`
	IfNoOutgoingContext string `json:"ifNoOutgoingContext"`
}

type GraphMarker struct {
	Ref     string `json:"ref"`
	Content string `json:"content"`
}

type GraphPlan struct {
	Nodes        []GraphNode        `json:"nodes"`
	Lookups      []GraphLookup      `json:"lookups"`
	EnsureEdges  []GraphEdge        `json:"ensureEdges"`
	ReplaceEdges []GraphReplacement `json:"replaceEdges"`
	RemoveEdges  []GraphEdge        `json:"removeEdges"`
	DeleteNodes  []GraphDeletion    `json:"deleteNodes"`
	Markers      []GraphMarker      `json:"markers"`
}

type GraphOperation struct {
	Phase   string `json:"phase"`
	Ref     string `json:"ref"`
	Target  string `json:"target,omitempty"`
	Context string `json:"context,omitempty"`
	Outcome string `json:"outcome"`
}

type GraphApplyReport struct {
	Status         string           `json:"status"`
	Resolved       map[string]int64 `json:"resolved"`
	Affected       []GraphIdentity  `json:"affected,omitempty"`
	Operations     []GraphOperation `json:"operations"`
	Phase          string           `json:"phase"`
	NodesCreated   int              `json:"nodesCreated"`
	NodesUpdated   int              `json:"nodesUpdated"`
	EdgesAdded     int              `json:"edgesAdded"`
	EdgesUpdated   int              `json:"edgesUpdated"`
	NodesUnchanged int              `json:"nodesUnchanged"`
	EdgesRemoved   int              `json:"edgesRemoved"`
	Error          string           `json:"error,omitempty"`
}

type GraphWriter interface {
	ApplyGraph(context.Context, GraphWriteScope, GraphPlan) GraphApplyReport
}

type graphApplyReceipt struct{ GraphApplyReport }

func ValidGraphKey(key string) bool {
	return strings.TrimSpace(key) != "" && utf8.ValidString(key) && !strings.ContainsAny(key, "%_\x00\r\n") && !strings.Contains(key, " — ")
}

func (s GraphWriteScope) Validate() error {
	if s.Root <= 0 || len(s.Types) == 0 {
		return fmt.Errorf("graph scope requires root and types")
	}
	seen := map[string]bool{}
	for _, kind := range s.Types {
		if strings.TrimSpace(kind) == "" || !utf8.ValidString(kind) || seen[kind] {
			return fmt.Errorf("invalid graph types")
		}
		seen[kind] = true
	}
	return nil
}

func (p GraphPlan) Validate(s GraphWriteScope) error {
	if err := s.Validate(); err != nil {
		return err
	}
	allowed := map[string]bool{}
	for _, kind := range s.Types {
		allowed[kind] = true
	}
	refs := map[string]bool{}
	identities := map[[2]string]bool{}
	nodes := map[string]bool{}
	add := func(ref, kind, key string) error {
		identity := [2]string{kind, key}
		if !pathKey.MatchString(ref) || refs[ref] || !allowed[kind] || !ValidGraphKey(key) || identities[identity] {
			return fmt.Errorf("invalid or duplicate graph identity")
		}
		refs[ref] = true
		identities[identity] = true
		return nil
	}
	for _, n := range p.Nodes {
		if err := add(n.Ref, n.Type, n.Key); err != nil {
			return err
		}
		if n.Name != n.Key && !strings.HasPrefix(n.Name, n.Key+" — ") || !utf8.ValidString(n.Name) || !utf8.ValidString(n.Content) {
			return fmt.Errorf("invalid graph node bytes or name")
		}
		nodes[n.Ref] = true
	}
	for _, n := range p.Lookups {
		if err := add(n.Ref, n.Type, n.Key); err != nil {
			return err
		}
	}
	pairs := map[[2]string]GraphEdge{}
	pair := func(a, b string) [2]string {
		if a > b {
			a, b = b, a
		}
		return [2]string{a, b}
	}
	checkEdge := func(e GraphEdge) error {
		if !refs[e.Source] || !refs[e.Target] || e.Source == e.Target || e.LinkType != "Unidirectional" || strings.TrimSpace(e.Context) == "" || !utf8.ValidString(e.Context) {
			return fmt.Errorf("invalid graph edge")
		}
		return nil
	}
	for _, e := range p.EnsureEdges {
		if err := checkEdge(e); err != nil {
			return err
		}
		k := pair(e.Source, e.Target)
		if prior, ok := pairs[k]; ok && prior != e {
			return fmt.Errorf("conflicting graph pair")
		}
		pairs[k] = e
	}
	slots := map[[2]string]bool{}
	for _, e := range p.ReplaceEdges {
		slot := [2]string{e.Source, e.Context}
		if !refs[e.Source] || strings.TrimSpace(e.Context) == "" || slots[slot] {
			return fmt.Errorf("invalid replacement")
		}
		slots[slot] = true
		if e.Target != nil {
			edge := GraphEdge{Source: e.Source, Target: *e.Target, LinkType: "Unidirectional", Context: e.Context}
			if err := checkEdge(edge); err != nil {
				return err
			}
			k := pair(edge.Source, edge.Target)
			if prior, ok := pairs[k]; ok && prior != edge {
				return fmt.Errorf("conflicting graph replacement")
			}
			pairs[k] = edge
		}
		for _, prior := range pairs {
			if prior.Source == e.Source && prior.Context == e.Context && (e.Target == nil || prior.Target != *e.Target) {
				return fmt.Errorf("conflicting replacement target")
			}
		}
	}
	removed := map[[2]string]bool{}
	for _, e := range p.RemoveEdges {
		if err := checkEdge(e); err != nil {
			return err
		}
		k := pair(e.Source, e.Target)
		if _, ok := pairs[k]; ok || removed[k] {
			return fmt.Errorf("conflicting graph removal")
		}
		removed[k] = true
	}
	deleted := map[string]bool{}
	for _, d := range p.DeleteNodes {
		if !refs[d.Ref] || strings.TrimSpace(d.IfNoOutgoingContext) == "" || deleted[d.Ref] {
			return fmt.Errorf("invalid graph deletion")
		}
		deleted[d.Ref] = true
	}
	markers := map[string]bool{}
	for _, m := range p.Markers {
		if !nodes[m.Ref] || deleted[m.Ref] || markers[m.Ref] || !utf8.ValidString(m.Content) {
			return fmt.Errorf("invalid graph marker")
		}
		markers[m.Ref] = true
	}
	for _, e := range pairs {
		if deleted[e.Source] || deleted[e.Target] {
			return fmt.Errorf("ensured endpoint is deleted")
		}
	}
	return nil
}

func (e *Engine) applyGraphTool(ctx context.Context, tool Tool, args map[string]any, r *transportRuntime) any {
	reject := func(message string) any {
		return map[string]any{"ok": false, "error": failure("graph_apply_rejected", message)}
	}
	if r.graphUnresolved {
		return reject("unresolved graph effects require operator reconciliation before another apply")
	}
	if tool.GraphWrite == nil || tool.GraphWrite.Validate() != nil {
		return reject("authored graph scope unavailable")
	}
	if len(args) != 1 {
		return reject("graphApply requires only plan")
	}
	raw, err := json.Marshal(args["plan"])
	if err != nil || string(raw) == "null" {
		return reject("invalid graph plan")
	}
	var plan GraphPlan
	if decode(string(raw), &plan) != nil || plan.Validate(*tool.GraphWrite) != nil {
		return reject("invalid graph plan")
	}
	writer, ok := e.Graph.(GraphWriter)
	if !ok {
		return reject("graph writer unavailable")
	}
	report := writer.ApplyGraph(ctx, *tool.GraphWrite, plan)
	if report.Status == "UNKNOWN" {
		r.graphUnresolved = true
	}
	issued := &graphApplyReceipt{report}
	return map[string]any{"ok": report.Status == "COMPLETED", "value": issued}
}

func (r *GraphReplacement) UnmarshalJSON(data []byte) error {
	type replacement GraphReplacement
	var value replacement
	if err := decode(string(data), &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if _, ok := fields["target"]; !ok {
		return fmt.Errorf("replacement requires explicit target or null")
	}
	*r = GraphReplacement(value)
	return nil
}
