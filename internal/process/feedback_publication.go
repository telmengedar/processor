package process

import (
	"context"
	"fmt"

	"github.com/telmengedar/processor/internal/loop"
)

type FeedbackPublisher interface {
	Graph
	Publisher
	TextPublisher
}

type FeedbackMemoryRoot struct {
	ID     int64
	SHA256 string
}

type FeedbackPublicationFailure struct {
	Cause               error
	CreatedNodes        []int64
	UncertainAllocation bool
}

func (e *FeedbackPublicationFailure) Error() string { return e.Cause.Error() }
func (e *FeedbackPublicationFailure) Unwrap() error { return e.Cause }

func ImportFeedback(ctx context.Context, publisher FeedbackPublisher, blueprint Blueprint, root FeedbackMemoryRoot) (Publication, error) {
	if root.ID <= 0 || len(root.SHA256) != 64 {
		return Publication{}, fmt.Errorf("feedback publication requires an explicit pinned memory root")
	}
	node, found, err := publisher.Node(ctx, root.ID, nil)
	if err != nil {
		return Publication{}, fmt.Errorf("feedback memory root read: %w", err)
	}
	if !found || node.Type != "memory-root" || node.Name != "Feedback memory (mamgo)" || Hash(node.Content) != root.SHA256 {
		return Publication{}, fmt.Errorf("feedback memory root pin mismatch")
	}
	roots := 0
	for _, member := range blueprint.Nodes {
		if member.Symbol == "data_root" {
			roots++
			body, ok := member.Body.(string)
			if !ok || member.Type != node.Type || member.Name != node.Name || body != node.Content {
				return Publication{}, fmt.Errorf("feedback blueprint memory root mismatch")
			}
		} else if member.Type == "memory-root" {
			return Publication{}, fmt.Errorf("feedback blueprint has another memory root")
		}
	}
	if roots != 1 {
		return Publication{}, fmt.Errorf("feedback blueprint requires one data_root member")
	}
	for _, edge := range blueprint.Edges {
		if edge.From == "data_root" || edge.To == "data_root" {
			return Publication{}, fmt.Errorf("feedback memory root must have no edges")
		}
	}
	adapter := &feedbackRootPublisher{FeedbackPublisher: publisher, root: node}
	publication, err := Import(ctx, adapter, blueprint)
	if err != nil {
		return publication, adapter.failure(err)
	}
	if err := adapter.verify(ctx); err != nil {
		return publication, adapter.failure(err)
	}
	return publication, nil
}

type feedbackRootPublisher struct {
	FeedbackPublisher
	root      loop.Anchor
	allocated bool
	created   []int64
	uncertain bool
}

func (p *feedbackRootPublisher) verify(ctx context.Context) error {
	node, found, err := p.FeedbackPublisher.Node(ctx, p.root.ID, nil)
	if err != nil {
		return fmt.Errorf("feedback memory root read: %w", err)
	}
	if !found || node.Type != p.root.Type || node.Name != p.root.Name || node.Content != p.root.Content {
		return fmt.Errorf("feedback memory root changed during publication")
	}
	return nil
}

func (p *feedbackRootPublisher) CreateProcessNode(ctx context.Context, kind, name string) (int64, error) {
	if kind == "memory-root" {
		if p.allocated || name != p.root.Name {
			return 0, fmt.Errorf("feedback memory root allocation mismatch")
		}
		if err := p.verify(ctx); err != nil {
			return 0, err
		}
		p.allocated = true
		return p.root.ID, nil
	}
	id, err := p.FeedbackPublisher.CreateProcessNode(ctx, kind, name)
	if id > 0 {
		p.created = append(p.created, id)
	}
	if err != nil {
		p.uncertain = true
	}
	return id, err
}

func (p *feedbackRootPublisher) SetProcessContent(ctx context.Context, id int64, body string) error {
	if id == p.root.ID {
		return fmt.Errorf("feedback memory root JSON write denied")
	}
	return p.FeedbackPublisher.SetProcessContent(ctx, id, body)
}

func (p *feedbackRootPublisher) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	if id == p.root.ID {
		if body != p.root.Content {
			return fmt.Errorf("feedback memory root content write denied")
		}
		return p.verify(ctx)
	}
	return p.FeedbackPublisher.SetProcessTextContent(ctx, id, body)
}

func (p *feedbackRootPublisher) failure(cause error) error {
	return &FeedbackPublicationFailure{Cause: cause, CreatedNodes: append([]int64(nil), p.created...), UncertainAllocation: p.uncertain}
}
