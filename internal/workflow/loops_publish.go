package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/telmengedar/processor/internal/process"
)

type rooted struct {
	LoopStore
	root int64
}

func (r rooted) CreateProcessNode(ctx context.Context, nodeType, name string) (int64, error) {
	return r.LoopStore.CreateRootedNode(ctx, r.root, nodeType, name)
}

type revision struct {
	identity  process.Identity
	record    HistoryRecord
	members   map[string]int64
	warnings  []Finding
	allocated []int64
}

func existingMembers(b process.Blueprint, binding *MemberBinding) []process.ExistingMember {
	if binding == nil {
		return nil
	}
	existing := process.ExistingMember{Symbol: binding.Symbol, ID: binding.ID}
	for _, node := range b.Nodes {
		if node.Symbol != binding.Symbol {
			continue
		}
		if content, declared := process.DeclaredContent(b, node); declared {
			existing.SHA256 = process.Hash(content)
		}
	}
	return []process.ExistingMember{existing}
}

func refusedBinding(err error) error {
	var refusal *process.Error
	if errors.As(err, &refusal) {
		return &Rejected{Message: refusal.Message}
	}
	return ErrGraphUnavailable
}

func allocated(p process.Publication, binding *MemberBinding) []int64 {
	var ids []int64
	if p.ProcessID > 0 {
		ids = append(ids, p.ProcessID)
	}
	for symbol, id := range p.Members {
		if binding == nil || symbol != binding.Symbol {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (l *Loops) freeRevisionName(ctx context.Context, loopName string, from int) (string, error) {
	for k := from; k < from+maxRevisionNames; k++ {
		name := fmt.Sprintf("%s \u00b7 r%d", loopName, k)
		taken, err := l.Store.FindNodes(ctx, name, "process")
		if err != nil {
			return "", ErrGraphUnavailable
		}
		if len(taken) == 0 {
			return name, nil
		}
	}
	return "", &PublicationFailure{NoFreeName: true}
}

func (l *Loops) publishRevision(ctx context.Context, loopName string, number int, b process.Blueprint, binding *MemberBinding, base int64, note string) (revision, error) {
	name, err := l.freeRevisionName(ctx, loopName, number)
	if err != nil {
		return revision{}, err
	}
	b.Name = name
	validation := Validate(ctx, b)
	if !validation.Valid {
		return revision{}, &Invalid{Validation: validation}
	}
	if err := l.Python.Admit(ctx, b); err != nil {
		return revision{}, err
	}
	published, err := process.Import(ctx, rooted{l.Store, l.Root}, b, existingMembers(b, binding)...)
	if err != nil {
		if published.Hold && published.ProcessID == 0 && !published.UncertainAllocation {
			return revision{}, refusedBinding(err)
		}
		return revision{}, &PublicationFailure{Allocated: allocated(published, binding)}
	}
	ids := allocated(published, binding)
	placed := map[int64]process.Position{}
	for _, node := range b.Nodes {
		if node.Position != nil {
			placed[published.Members[node.Symbol]] = *node.Position
		}
	}
	if len(placed) > 0 {
		layout, err := l.createLayout(ctx, published.ProcessID, placed)
		if layout != 0 {
			ids = append(ids, layout)
		}
		if err != nil {
			return revision{}, &PublicationFailure{Allocated: ids}
		}
	}
	checked, err := l.Reader.Check(ctx, published.ProcessID)
	if err != nil || checked.Integrity.Status != statusLoadable {
		return revision{}, &PublicationFailure{Unverified: true, Allocated: ids}
	}
	return revision{identity: checked.Process, record: HistoryRecord{Revision: published.ProcessID, Name: b.Name, BasedOn: base, CreatedAt: now(), Note: note}, members: published.Members, warnings: validation.Warnings, allocated: ids}, nil
}

func (l *Loops) adopt(ctx context.Context, id int64, note string) (revision, error) {
	checked, _, snapshot, err := l.Reader.load(ctx, id)
	if err != nil {
		return revision{}, err
	}
	if checked.OperatorManaged {
		return revision{}, ErrOperatorManaged
	}
	if checked.Integrity.Status != statusLoadable {
		return revision{}, &Rejected{Message: "the revision does not load now"}
	}
	if err := l.Python.AdmitLoaded(ctx, snapshot); err != nil {
		return revision{}, err
	}
	if err := l.ensureUnowned(ctx, id); err != nil {
		return revision{}, err
	}
	return revision{identity: checked.Process, record: HistoryRecord{Revision: id, Name: checked.Process.Name, CreatedAt: now(), Note: note}, warnings: []Finding{}}, nil
}

func (l *Loops) ensureUnowned(ctx context.Context, revisionID int64) error {
	index, err := l.index(ctx)
	if err != nil {
		return err
	}
	if owner, listed := index.owner[revisionID]; listed {
		return &RevisionInLoop{Loop: owner}
	}
	return nil
}

func (l *Loops) link(ctx context.Context, source, target int64, verb string) error {
	return l.Store.LinkProcessNodes(ctx, process.Edge{Source: source, Target: target, LinkType: "Unidirectional", Context: verb})
}

// Create files a loop whose first revision is either published from a Blueprint or adopted from an existing process; a revision that does not complete leaves no loop behind.
func (l *Loops) Create(ctx context.Context, request NewLoop) (Published, error) {
	l.names.Lock()
	defer l.names.Unlock()
	if err := l.nameFree(ctx, request.Name, 0); err != nil {
		return Published{}, err
	}
	var first revision
	var err error
	if request.Adopt != nil {
		first, err = l.adopt(ctx, *request.Adopt, request.Note)
	} else {
		first, err = l.publishRevision(ctx, request.Name, 1, *request.Blueprint, request.Binding, 0, request.Note)
	}
	if err != nil {
		return Published{}, err
	}
	body := loopBody{Description: request.Description, Current: first.record.Revision, History: []HistoryRecord{first.record}}
	id, err := l.Store.CreateRootedNode(ctx, l.Root, LoopNodeType, request.Name)
	if err != nil {
		return Published{}, &PublicationFailure{Allocated: first.allocated}
	}
	if err := l.link(ctx, id, first.record.Revision, "revision"); err != nil {
		return Published{}, l.abandon(ctx, id, first.allocated)
	}
	if l.write(ctx, id, &body) != nil {
		return Published{}, l.abandon(ctx, id, first.allocated)
	}
	return l.published(ctx, id, request.Name, body, first)
}

func (l *Loops) abandon(ctx context.Context, shell int64, left []int64) error {
	if l.Store.DiscardNode(context.WithoutCancel(ctx), shell) != nil {
		left = append(left, shell)
	}
	return &PublicationFailure{Allocated: left}
}

func (l *Loops) published(ctx context.Context, id int64, name string, body loopBody, made revision) (Published, error) {
	view, err := l.view(ctx, id, name, body)
	if err != nil {
		return Published{}, err
	}
	return Published{Loop: view, Revision: &made.identity, Members: made.members, Warnings: made.warnings}, nil
}

// Publish files an edit as a new revision and points the loop at it, provided base is still the loop's current revision.
func (l *Loops) Publish(ctx context.Context, id int64, request NewRevision) (Published, error) {
	defer l.lock(id)()
	body, node, err := l.read(ctx, id)
	if err != nil {
		return Published{}, err
	}
	if request.BaseRevision != body.Current {
		return Published{}, &RevisionConflict{Current: body.Current}
	}
	next, err := l.publishRevision(ctx, node.Name, len(body.History)+1, request.Blueprint, request.Binding, body.Current, request.Note)
	if err != nil {
		return Published{}, err
	}
	added := next.record.Revision
	if l.link(ctx, id, added, "revision") != nil || l.link(ctx, added, body.Current, "supersedes") != nil {
		return Published{}, &PublicationFailure{Allocated: next.allocated}
	}
	body.History, body.Current = append(body.History, next.record), added
	if l.write(ctx, id, &body) != nil {
		return Published{}, &PublicationFailure{Allocated: next.allocated}
	}
	return l.published(ctx, id, node.Name, body, next)
}
