package process

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/telmengedar/processor/internal/loop"
)

// Provenance names the member node an exported symbol was read from.
type Provenance struct {
	Node   int64  `json:"node"`
	Type   string `json:"type"`
	SHA256 string `json:"sha256"`
}

// Export renders a loaded revision as the Blueprint Import would publish it again, with the symbol-to-member map.
func Export(s *Snapshot) (Blueprint, map[string]Provenance, error) {
	d := s.Definition
	symbols := exportSymbols(s)
	order := map[int64]int{}
	for i, member := range d.Members {
		order[member.ID] = i
	}
	b := Blueprint{MaxVisits: d.MaxVisits, MaxJudgements: d.MaxJudgements, MaxDispatches: d.MaxDispatches, Version: d.Version, Name: s.Name, Entry: symbols[d.Entry], Inputs: d.Inputs, Outputs: d.Outputs, Nodes: make([]DraftNode, 0, len(d.Members)), Edges: []DraftEdge{}}
	if d.ContextBytes > 0 {
		b.ContextBytes = json.RawMessage(strconv.Itoa(d.ContextBytes))
	}
	if d.Exception != 0 {
		b.Exception = symbols[d.Exception]
	}
	provenance := make(map[string]Provenance, len(d.Members))
	for _, member := range d.Members {
		node := s.Nodes[member.ID]
		body, err := exportBody(node, d.Version, symbols)
		if err != nil {
			return Blueprint{}, nil, err
		}
		symbol := symbols[member.ID]
		b.Nodes = append(b.Nodes, DraftNode{Symbol: symbol, Type: node.Type, Name: node.Name, Body: body})
		provenance[symbol] = Provenance{Node: member.ID, Type: node.Type, SHA256: s.Hashes[member.ID]}
	}
	type row struct {
		from, to int
		role     string
		edge     DraftEdge
	}
	rows := []row{}
	for _, edges := range s.Edges {
		for _, edge := range edges {
			t, _, _ := transition(edge)
			rows = append(rows, row{from: order[edge.Source], to: order[edge.Target], edge: DraftEdge{Name: t.Name, From: symbols[edge.Source], To: symbols[edge.Target], When: t.When, Default: t.Default}})
		}
	}
	for _, edge := range s.References {
		ref, _, _ := referenceEdge(edge)
		rows = append(rows, row{from: order[edge.Source], to: order[edge.Target], role: ref.Role, edge: DraftEdge{From: symbols[edge.Source], To: symbols[edge.Target], Role: ref.Role}})
	}
	sort.Slice(rows, func(i, j int) bool {
		a, z := rows[i], rows[j]
		if a.from != z.from {
			return a.from < z.from
		}
		if a.to != z.to {
			return a.to < z.to
		}
		return a.role < z.role
	})
	for _, r := range rows {
		b.Edges = append(b.Edges, r.edge)
	}
	return b, provenance, nil
}

func exportSymbols(s *Snapshot) map[int64]string {
	symbols := map[int64]string{}
	used := map[string]bool{}
	for _, member := range s.Definition.Members {
		if step, ok := s.Steps[member.ID]; ok {
			symbols[member.ID] = step.Key
			used[step.Key] = true
		}
	}
	for i, member := range s.Definition.Members {
		if _, ok := symbols[member.ID]; ok {
			continue
		}
		node := s.Nodes[member.ID]
		symbol := node.Name
		if !pathKey.MatchString(symbol) || used[symbol] {
			symbol = typeSlug(node.Type) + fmt.Sprintf("_%d", i+1)
			for used[symbol] {
				symbol += "_"
			}
		}
		symbols[member.ID] = symbol
		used[symbol] = true
	}
	return symbols
}

func typeSlug(nodeType string) string {
	slug := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			return r
		}
		return '_'
	}, nodeType)
	if !pathKey.MatchString(slug) {
		return "_" + slug
	}
	return slug
}

func exportBody(node loop.Anchor, version int, symbols map[int64]string) (any, error) {
	if version == 2 && node.Type != "process-step" && node.Type != "process-tool" {
		return node.Content, nil
	}
	d := json.NewDecoder(strings.NewReader(node.Content))
	d.UseNumber()
	var body any
	if err := d.Decode(&body); err != nil {
		return nil, failure("export_failed", "member body is not JSON")
	}
	object, ok := body.(map[string]any)
	if !ok {
		return nil, failure("export_failed", "member body is not an object")
	}
	var err error
	switch node.Type {
	case "process-step":
		err = exportStepRefs(object, symbols)
	case "process-tool":
		if err = exportRef(object, "code", symbols); err != nil {
			return nil, err
		}
		if scope, ok := object["graphRead"].(map[string]any); ok {
			if err = exportRef(scope, "root", symbols); err != nil {
				return nil, err
			}
		}
		if scope, ok := object["graphWrite"].(map[string]any); ok {
			if err = exportRef(scope, "root", symbols); err != nil {
				return nil, err
			}
		}
		if memory, ok := object["memory"].(map[string]any); ok {
			for _, field := range []string{"root", "anchor"} {
				if err = exportRef(memory, field, symbols); err != nil {
					break
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return object, nil
}

func exportStepRefs(step map[string]any, symbols map[int64]string) error {
	if err := exportRef(step, "tool", symbols); err != nil {
		return err
	}
	if tools, ok := step["tools"].([]any); ok {
		for i := range tools {
			holder := map[string]any{"tool": tools[i]}
			if err := exportRef(holder, "tool", symbols); err != nil {
				return err
			}
			tools[i] = holder["tool"]
		}
	}
	if items, ok := step["context"].([]any); ok {
		for _, item := range items {
			if fields, ok := item.(map[string]any); ok {
				if err := exportRef(fields, "node", symbols); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func exportRef(fields map[string]any, key string, symbols map[int64]string) error {
	number, ok := fields[key].(json.Number)
	if !ok {
		return nil
	}
	id, err := number.Int64()
	if err != nil || id <= 0 {
		return nil
	}
	symbol, ok := symbols[id]
	if !ok {
		return failure("export_failed", "member reference outside members")
	}
	fields[key] = map[string]any{"nodeRef": symbol}
	return nil
}
