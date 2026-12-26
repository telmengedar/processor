package process

import (
	"context"
	"encoding/json"

	"github.com/telmengedar/processor/internal/loop"
)

type memberReader interface {
	Node(context.Context, int64, loop.Filter) (loop.Anchor, bool, error)
}

type boundMember struct {
	binding  ExistingMember
	expected loop.Anchor
	reader   memberReader
}

func bindExisting(ctx context.Context, p Publisher, b Blueprint, bindings []ExistingMember) (*boundMember, error) {
	refuse := func() (*boundMember, error) {
		return nil, failure("invalid_binding", "existing member binding does not match the reviewed artifact")
	}
	if len(bindings) != 1 {
		return refuse()
	}
	binding := bindings[0]
	if binding.ID <= 0 || !ValidSymbol(binding.Symbol) {
		return refuse()
	}
	reader, ok := p.(memberReader)
	if !ok {
		return refuse()
	}
	var member *DraftNode
	for i := range b.Nodes {
		if b.Nodes[i].Symbol == binding.Symbol {
			member = &b.Nodes[i]
		}
	}
	if member == nil {
		return refuse()
	}
	for _, edge := range b.Edges {
		if edge.From == binding.Symbol || edge.To == binding.Symbol {
			return refuse()
		}
	}
	content, declared := DeclaredContent(b, *member)
	if !declared || Hash(content) != binding.SHA256 {
		return refuse()
	}
	bound := &boundMember{binding: binding, expected: loop.Anchor{ID: binding.ID, Type: member.Type, Name: member.Name, Content: content}, reader: reader}
	if err := bound.verify(ctx); err != nil {
		return nil, err
	}
	return bound, nil
}

// DeclaredContent is the content an existing node must hold to be bound as member of b, and false when the member declares none.
func DeclaredContent(b Blueprint, member DraftNode) (string, bool) {
	if b.Version == 2 && member.Type != "process-step" && member.Type != "process-tool" {
		content, ok := member.Body.(string)
		return content, ok
	}
	body, err := resolveSymbols(jsonValue(member.Body), func(string) (int64, bool) { return 0, false })
	if err != nil {
		return "", false
	}
	raw, err := json.Marshal(body)
	return string(raw), err == nil
}

func (b *boundMember) verify(ctx context.Context) error {
	n, found, err := b.reader.Node(ctx, b.binding.ID, nil)
	if err != nil {
		return err
	}
	if !found || n.ID != b.expected.ID || n.Type != b.expected.Type || n.Name != b.expected.Name || n.Content != b.expected.Content || Hash(n.Content) != b.binding.SHA256 {
		return failure("definition_changed", "existing member pin is unavailable or changed")
	}
	return nil
}
