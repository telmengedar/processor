package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/telmengedar/processor/internal/loop"
)

type DraftNode struct {
	Symbol string `json:"symbol"`
	Type   string `json:"type"`
	Name   string `json:"name"`
	Body   any    `json:"body"`

	Position *Position `json:"position,omitempty"`
}

type DraftEdge struct {
	Name    string     `json:"name,omitempty"`
	From    string     `json:"from"`
	To      string     `json:"to"`
	When    *Predicate `json:"when,omitempty"`
	Default bool       `json:"default,omitempty"`
	Role    string     `json:"role,omitempty"`
}

type Blueprint struct {
	ContextBytes  json.RawMessage        `json:"contextBytes,omitempty"`
	MaxVisits     int                    `json:"maxVisits,omitempty"`
	MaxJudgements int                    `json:"maxJudgements,omitempty"`
	MaxDispatches int                    `json:"maxDispatches,omitempty"`
	Exception     string                 `json:"exception,omitempty"`
	Version       int                    `json:"version,omitempty"`
	Name          string                 `json:"name"`
	Entry         string                 `json:"entry"`
	Inputs        map[string]Declaration `json:"inputs"`
	Outputs       map[string]Declaration `json:"outputs"`
	Nodes         []DraftNode            `json:"nodes"`
	Edges         []DraftEdge            `json:"edges"`
}

type Publisher interface {
	CreateProcessNode(context.Context, string, string) (int64, error)
	SetProcessContent(context.Context, int64, string) error
	LinkProcessNodes(context.Context, Edge) error
}

type TextPublisher interface {
	SetProcessTextContent(context.Context, int64, string) error
}

type Publication struct {
	ProcessID           int64            `json:"processId"`
	Members             map[string]int64 `json:"members"`
	Hold                bool             `json:"hold,omitempty"`
	UncertainAllocation bool             `json:"uncertainAllocation,omitempty"`
}

// ExistingMember binds one declared member to an immutable destination node.
type ExistingMember struct {
	Symbol string
	ID     int64
	SHA256 string
}

func Import(ctx context.Context, p Publisher, b Blueprint, bindings ...ExistingMember) (Publication, error) {
	if err := Validate(ctx, b); err != nil {
		return Publication{}, err
	}
	if len(bindings) == 0 {
		return publish(ctx, p, b, nil)
	}
	bound, err := bindExisting(ctx, p, b, bindings)
	if err != nil {
		return Publication{Hold: true}, err
	}
	result, err := publish(ctx, p, b, bound)
	result.Hold = err != nil
	return result, err
}

// Validate runs the staged import of b, ending in the executor's own Load, against an in-memory graph and writes nowhere else.
func Validate(ctx context.Context, b Blueprint) error {
	_, err := publish(ctx, &draftGraph{nodes: map[int64]loop.Anchor{}}, b, nil)
	return err
}

// ValidSymbol reports whether s is a legal Blueprint symbol.
func ValidSymbol(s string) bool { return pathKey.MatchString(s) }

type draftGraph struct {
	nodes map[int64]loop.Anchor
	edges []Edge
}

func (g *draftGraph) CreateProcessNode(_ context.Context, t, n string) (int64, error) {
	id := int64(len(g.nodes) + 1)
	g.nodes[id] = loop.Anchor{ID: id, Type: t, Name: n}
	return id, nil
}
func (g *draftGraph) SetProcessContent(_ context.Context, id int64, body string) error {
	n := g.nodes[id]
	n.Content = body
	g.nodes[id] = n
	return nil
}
func (g *draftGraph) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return g.SetProcessContent(ctx, id, body)
}
func (g *draftGraph) LinkProcessNodes(_ context.Context, e Edge) error {
	g.edges = append(g.edges, e)
	return nil
}
func (g *draftGraph) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	n, ok := g.nodes[id]
	return n, ok, nil
}
func (g *draftGraph) FindNodes(_ context.Context, name, t string) ([]loop.Anchor, error) {
	var r []loop.Anchor
	for _, n := range g.nodes {
		if n.Name == name && n.Type == t {
			r = append(r, n)
		}
	}
	return r, nil
}
func (g *draftGraph) Links(_ context.Context, id int64) ([]Edge, error) {
	var r []Edge
	for _, e := range g.edges {
		if e.Source == id || e.Target == id {
			r = append(r, e)
		}
	}
	return r, nil
}
func (g *draftGraph) Recall(context.Context, loop.RecallRequest) ([]loop.Candidate, error) {
	return nil, fmt.Errorf("draft graph cannot recall")
}

func publish(ctx context.Context, p Publisher, b Blueprint, bound *boundMember) (Publication, error) {
	r := Publication{Members: map[string]int64{}}
	if b.Name == "" || len(b.Nodes) == 0 {
		return r, failure("invalid_definition", "invalid import bounds")
	}
	contextBytes := 0
	if b.ContextBytes != nil && (json.Unmarshal(b.ContextBytes, &contextBytes) != nil || contextBytes <= 0) {
		return r, failure("invalid_definition", "contextBytes must be a positive integer")
	}
	symbols := map[string]bool{}
	for _, node := range b.Nodes {
		if !pathKey.MatchString(node.Symbol) || symbols[node.Symbol] || (b.Version != 2 && node.Type != "process-step" && node.Type != "process-tool") || node.Type == "" || node.Type == "process" {
			return r, failure("invalid_definition", "invalid import node")
		}
		symbols[node.Symbol] = true
	}
	if !symbols[b.Entry] || b.Exception != "" && !symbols[b.Exception] {
		return r, failure("invalid_definition", "import entry missing")
	}
	pairs := map[[2]string]bool{}
	for _, edge := range b.Edges {
		a, z := edge.From, edge.To
		if a > z {
			a, z = z, a
		}
		pair := [2]string{a, z}
		if !symbols[a] || !symbols[z] || a == z || pairs[pair] {
			return r, failure("invalid_definition", "import has invalid or repeated edge pair")
		}
		pairs[pair] = true
	}
	var err error
	r.ProcessID, err = p.CreateProcessNode(ctx, "process", b.Name)
	if err != nil {
		if bound != nil {
			r.UncertainAllocation = true
		}
		return r, err
	}
	for _, node := range b.Nodes {
		if bound != nil && node.Symbol == bound.binding.Symbol {
			r.Members[node.Symbol] = bound.binding.ID
			continue
		}
		id, err := p.CreateProcessNode(ctx, node.Type, node.Name)
		if err != nil {
			if bound != nil {
				r.UncertainAllocation = true
				if id > 0 {
					r.Members[node.Symbol] = id
				}
			}
			return r, err
		}
		r.Members[node.Symbol] = id
	}
	version := b.Version
	if version == 0 {
		version = 1
	}
	d := Definition{ContextBytes: contextBytes, MaxVisits: b.MaxVisits, MaxJudgements: b.MaxJudgements, MaxDispatches: b.MaxDispatches, Exception: r.Members[b.Exception], Version: version, Entry: r.Members[b.Entry], Inputs: b.Inputs, Outputs: b.Outputs, Members: []Member{}}
	resolved := &draftGraph{nodes: map[int64]loop.Anchor{r.ProcessID: {ID: r.ProcessID, Type: "process", Name: b.Name}}}
	for _, node := range b.Nodes {
		var body any
		var err error
		if version == 2 && node.Type != "process-step" && node.Type != "process-tool" {
			body = node.Body
		} else {
			lookup := func(symbol string) (int64, bool) {
				id, ok := r.Members[symbol]
				return id, ok
			}
			body, err = resolveSymbols(jsonValue(node.Body), lookup)
			if err != nil {
				return r, unresolved(node, lookup, err)
			}
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			return r, err
		}
		if version == 2 && node.Type != "process-step" && node.Type != "process-tool" {
			raw, ok := body.(string)
			if !ok || !utf8.ValidString(raw) {
				return r, failure("invalid_definition", "data member body must be raw text")
			}
			encoded = []byte(raw)
		}
		id := r.Members[node.Symbol]
		resolved.nodes[id] = loop.Anchor{ID: id, Type: node.Type, Name: node.Name, Content: string(encoded)}
		d.Members = append(d.Members, Member{ID: r.Members[node.Symbol], SHA256: Hash(string(encoded))})
	}
	edges := make([]Edge, 0, len(b.Edges))
	for _, draft := range b.Edges {
		var metadata any = Transition{Name: draft.Name, Kind: "process-transition", When: draft.When, Default: draft.Default}
		if draft.Role != "" {
			if version != 2 || draft.When != nil || draft.Default || draft.Name != "" {
				return r, failure("invalid_definition", "invalid reference import")
			}
			metadata = Reference{Kind: "process-reference", Role: draft.Role}
		}
		context, err := json.Marshal(metadata)
		if err != nil {
			return r, err
		}
		edge := Edge{Source: r.Members[draft.From], Target: r.Members[draft.To], LinkType: "Unidirectional", Context: string(context)}
		if draft.Role != "" {
			if _, _, err := referenceEdge(edge); err != nil {
				return r, err
			}
		} else if _, _, err := transition(edge); err != nil {
			return r, err
		}
		edges = append(edges, edge)
	}
	d.TransitionsSHA256 = TransitionHash(edges)
	root, err := json.Marshal(d)
	if err != nil {
		return r, err
	}
	node := resolved.nodes[r.ProcessID]
	node.Content = string(root)
	resolved.nodes[r.ProcessID] = node
	resolved.edges = edges
	if _, err = Load(ctx, resolved, Request{ProcessID: r.ProcessID}); err != nil {
		return r, symbolic(err, r.Members)
	}
	for _, node := range b.Nodes {
		if bound != nil && node.Symbol == bound.binding.Symbol {
			continue
		}
		id := r.Members[node.Symbol]
		if version == 2 && node.Type != "process-step" && node.Type != "process-tool" {
			writer, ok := p.(TextPublisher)
			if !ok {
				return r, failure("invalid_definition", "publisher does not support raw Markdown members")
			}
			err = writer.SetProcessTextContent(ctx, id, resolved.nodes[id].Content)
		} else {
			err = p.SetProcessContent(ctx, id, resolved.nodes[id].Content)
		}
		if err != nil {
			return r, err
		}
	}
	for _, edge := range edges {
		if err = p.LinkProcessNodes(ctx, edge); err != nil {
			return r, err
		}
	}
	if bound != nil {
		if err = bound.verify(ctx); err != nil {
			return r, err
		}
	}
	if err = p.SetProcessContent(ctx, r.ProcessID, string(root)); err != nil {
		return r, err
	}
	return r, nil
}

func unresolved(node DraftNode, lookup func(string) (int64, bool), cause error) error {
	refusal := locatedError{cause, Location{Symbol: node.Symbol}}
	fields, _ := jsonValue(node.Body).(map[string]any)
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if _, err := resolveSymbols(fields[key], lookup); err != nil {
			if node.Type == "process-step" {
				refusal.where.Field = canonicalField[Step](key)
			} else {
				refusal.where.Field = canonicalField[Tool](key)
			}
			break
		}
	}
	return refusal
}

func symbolic(err error, members map[string]int64) error {
	var refusal *Error
	if errors.As(err, &refusal) && refusal.member != 0 {
		for symbol, id := range members {
			if id == refusal.member {
				refusal.where.Symbol = symbol
			}
		}
	}
	return err
}

func resolveSymbols(value any, lookup func(string) (int64, bool)) (any, error) {
	switch x := value.(type) {
	case map[string]any:
		if symbol, ok := x["nodeRef"].(string); ok && len(x) == 1 {
			id, ok := lookup(symbol)
			if !ok {
				return nil, fmt.Errorf("unknown member reference")
			}
			return id, nil
		}
		r := map[string]any{}
		for k, v := range x {
			value, err := resolveSymbols(v, lookup)
			if err != nil {
				return nil, err
			}
			r[k] = value
		}
		return r, nil
	case []any:
		r := make([]any, len(x))
		for i, v := range x {
			value, err := resolveSymbols(v, lookup)
			if err != nil {
				return nil, err
			}
			r[i] = value
		}
		return r, nil
	default:
		return value, nil
	}
}
