package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

// LoopNodeType is the graph node type every loop is filed as.
const LoopNodeType = "process-loop"

const (
	namePageSize     = 100
	maxRevisionNames = 32
)

// LoopQuery selects one page of loop nodes under a root by exact name.
type LoopQuery struct {
	Root     int64
	Name     string
	Count    int
	Continue int
}

// LoopRow is one loop node as the graph lists it.
type LoopRow struct {
	ID      int64
	Name    string
	Content string
}

// LoopPage is one page of loop rows with the cursor of the next page, if any.
type LoopPage struct {
	Rows     []LoopRow
	Continue *int
}

// LoopStore is the graph surface the loop service reads and writes.
type LoopStore interface {
	process.Graph
	process.Publisher
	process.TextPublisher
	CreateRootedNode(ctx context.Context, root int64, nodeType, name string) (int64, error)
	RenameNode(ctx context.Context, id int64, name string) error
	DiscardNode(ctx context.Context, id int64) error
	ListLoops(context.Context, LoopQuery) (LoopPage, error)
}

// MemberBinding names an existing node to use for one declared member instead of creating one.
type MemberBinding struct {
	Symbol string `json:"symbol"`
	ID     int64  `json:"id"`
}

// NewLoop is the request to create a loop from exactly one of a Blueprint or an existing revision.
type NewLoop struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Blueprint   *process.Blueprint `json:"blueprint,omitempty"`
	Adopt       *int64             `json:"adopt,omitempty"`
	Binding     *MemberBinding     `json:"binding,omitempty"`
	Note        string             `json:"note,omitempty"`
}

// NewRevision is the request to publish an edit of the loop's current revision.
type NewRevision struct {
	BaseRevision int64             `json:"baseRevision"`
	Blueprint    process.Blueprint `json:"blueprint"`
	Binding      *MemberBinding    `json:"binding,omitempty"`
	Note         string            `json:"note,omitempty"`
}

// LoopPatch is the request to change a loop's metadata; an absent field stays as it is.
type LoopPatch struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

// CurrentChange is the request to point a loop at a revision of its history.
type CurrentChange struct {
	RevisionID   int64 `json:"revisionId"`
	BaseRevision int64 `json:"baseRevision"`
}

// HistoryRecord is one revision a loop has held, as stored in the loop node.
type HistoryRecord struct {
	Revision  int64  `json:"revision"`
	Name      string `json:"name"`
	BasedOn   int64  `json:"basedOn,omitempty"`
	CreatedAt string `json:"createdAt"`
	Note      string `json:"note,omitempty"`
}

// HistoryEntry is a history record with whether it is the loop's current revision.
type HistoryEntry struct {
	HistoryRecord
	Current bool `json:"current"`
}

// RevisionRef names one revision.
type RevisionRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// LoopSummary is one row of the loop list.
type LoopSummary struct {
	ID          int64       `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Current     RevisionRef `json:"current"`
	Revisions   int         `json:"revisions"`
	ChangedAt   string      `json:"changedAt"`
}

// LoopList is one page of loop summaries.
type LoopList struct {
	Loops    []LoopSummary `json:"loops"`
	Continue *int          `json:"continue,omitempty"`
}

// LoopView is one loop with its current revision's identity and integrity and its whole history; Current.ID is the token a write must present.
type LoopView struct {
	ID          int64            `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Current     process.Identity `json:"current"`
	Integrity   Integrity        `json:"integrity"`
	ChangedAt   string           `json:"changedAt"`
	History     []HistoryEntry   `json:"history"`
}

// Published is a loop after a write, with the revision, member ids and warnings of the publication that caused it, if any.
type Published struct {
	Loop     LoopView          `json:"loop"`
	Revision *process.Identity `json:"revision,omitempty"`
	Members  map[string]int64  `json:"members,omitempty"`
	Warnings []Finding         `json:"warnings"`
}

type loopBody struct {
	Description string          `json:"description"`
	Current     int64           `json:"current"`
	ChangedAt   string          `json:"changedAt"`
	History     []HistoryRecord `json:"history"`
}

// Loops serves loops filed under one root: stable handles over immutable revisions with a compare-and-set current pointer.
type Loops struct {
	Store  LoopStore
	Reader *Reader
	Root   int64
	Python process.Python

	names sync.Mutex
	mu    sync.Mutex
	locks map[int64]*sync.Mutex
	users map[int64]int
}

// NewLoops serves loops filed under root in store, reading revisions through reader.
func NewLoops(store LoopStore, reader *Reader, root int64) *Loops {
	l := &Loops{Store: store, Reader: reader, Root: root, locks: map[int64]*sync.Mutex{}, users: map[int64]int{}}
	reader.loops = l
	return l
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func (l *Loops) lock(id int64) func() {
	l.mu.Lock()
	m := l.locks[id]
	if m == nil {
		m = &sync.Mutex{}
		l.locks[id] = m
	}
	l.users[id]++
	l.mu.Unlock()
	m.Lock()
	return func() {
		m.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.users[id]--; l.users[id] == 0 {
			delete(l.users, id)
			delete(l.locks, id)
		}
	}
}

func decodeLoop(content string) (loopBody, bool) {
	var body loopBody
	return body, json.Unmarshal([]byte(content), &body) == nil && body.Current > 0
}

func (l *Loops) read(ctx context.Context, id int64) (loopBody, loop.Anchor, error) {
	node, found, err := l.Store.Node(ctx, id, nil)
	if err != nil {
		return loopBody{}, node, ErrGraphUnavailable
	}
	body, ok := decodeLoop(node.Content)
	if !found || node.Type != LoopNodeType || !ok {
		return loopBody{}, node, ErrLoopNotFound
	}
	return body, node, nil
}

func (l *Loops) write(ctx context.Context, id int64, body *loopBody) error {
	body.ChangedAt = now()
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return l.Store.SetProcessContent(ctx, id, string(encoded))
}

func (b loopBody) currentName() string {
	for _, record := range b.History {
		if record.Revision == b.Current {
			return record.Name
		}
	}
	return ""
}

// List returns one page of loop summaries, newest first.
func (l *Loops) List(ctx context.Context, count, cursor int) (LoopList, error) {
	page, err := l.Store.ListLoops(ctx, LoopQuery{Root: l.Root, Count: count, Continue: cursor})
	if err != nil {
		return LoopList{}, ErrGraphUnavailable
	}
	list := LoopList{Loops: make([]LoopSummary, 0, len(page.Rows)), Continue: page.Continue}
	for _, row := range page.Rows {
		body, ok := decodeLoop(row.Content)
		if !ok {
			continue
		}
		list.Loops = append(list.Loops, LoopSummary{ID: row.ID, Name: row.Name, Description: body.Description, Current: RevisionRef{ID: body.Current, Name: body.currentName()}, Revisions: len(body.History), ChangedAt: body.ChangedAt})
	}
	return list, nil
}

// Get returns one loop with its history and the integrity of its current revision.
func (l *Loops) Get(ctx context.Context, id int64) (LoopView, error) {
	body, node, err := l.read(ctx, id)
	if err != nil {
		return LoopView{}, err
	}
	return l.view(ctx, id, node.Name, body)
}

func (l *Loops) view(ctx context.Context, id int64, name string, body loopBody) (LoopView, error) {
	current, err := l.Reader.Check(ctx, body.Current)
	if errors.Is(err, ErrNotFound) {
		current = Revision{Process: process.Identity{ID: body.Current, Name: body.currentName()}, Integrity: Integrity{Status: statusNotLoadable, Code: "not_found", Message: "the revision no longer exists"}}
	} else if err != nil {
		return LoopView{}, err
	}
	view := LoopView{ID: id, Name: name, Description: body.Description, Current: current.Process, Integrity: current.Integrity, ChangedAt: body.ChangedAt, History: make([]HistoryEntry, 0, len(body.History))}
	for _, record := range body.History {
		view.History = append(view.History, HistoryEntry{HistoryRecord: record, Current: record.Revision == body.Current})
	}
	return view, nil
}

// Patch changes a loop's description and name without publishing a revision; a failed write leaves the name as it was.
func (l *Loops) Patch(ctx context.Context, id int64, patch LoopPatch) (LoopView, error) {
	defer l.lock(id)()
	body, node, err := l.read(ctx, id)
	if err != nil {
		return LoopView{}, err
	}
	previous := node.Name
	if patch.Name != nil && *patch.Name != node.Name {
		l.names.Lock()
		defer l.names.Unlock()
		if err := l.nameFree(ctx, *patch.Name, id); err != nil {
			return LoopView{}, err
		}
		if l.Store.RenameNode(ctx, id, *patch.Name) != nil {
			return LoopView{}, ErrGraphUnavailable
		}
		node.Name = *patch.Name
	}
	if patch.Description != nil {
		body.Description = *patch.Description
	}
	if l.write(ctx, id, &body) != nil {
		if node.Name != previous {
			_ = l.Store.RenameNode(context.WithoutCancel(ctx), id, previous)
		}
		return LoopView{}, ErrGraphUnavailable
	}
	return l.view(ctx, id, node.Name, body)
}

func (l *Loops) nameFree(ctx context.Context, name string, self int64) error {
	query := LoopQuery{Root: l.Root, Name: name, Count: namePageSize}
	seen := map[int]bool{}
	for {
		page, err := l.Store.ListLoops(ctx, query)
		if err != nil {
			return ErrGraphUnavailable
		}
		for _, row := range page.Rows {
			if row.Name == name && row.ID != self {
				return ErrNameTaken
			}
		}
		if page.Continue == nil {
			return nil
		}
		if seen[*page.Continue] {
			return ErrGraphUnavailable
		}
		seen[*page.Continue] = true
		query.Continue = *page.Continue
	}
}

// SetCurrent points a loop at a revision of its history, which must load now; naming the current revision again changes nothing.
func (l *Loops) SetCurrent(ctx context.Context, id int64, change CurrentChange) (LoopView, error) {
	defer l.lock(id)()
	body, node, err := l.read(ctx, id)
	if err != nil {
		return LoopView{}, err
	}
	if change.RevisionID != body.Current {
		if change.BaseRevision != body.Current {
			return LoopView{}, &RevisionConflict{Current: body.Current}
		}
		if !hasRevision(body, change.RevisionID) {
			return LoopView{}, &Rejected{Message: "the revision is not in this loop's history"}
		}
		target, err := l.Reader.Check(ctx, change.RevisionID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return LoopView{}, err
		}
		if err != nil || target.Integrity.Status != statusLoadable {
			return LoopView{}, &Rejected{Message: "the revision does not load now"}
		}
		body.Current = change.RevisionID
		if l.write(ctx, id, &body) != nil {
			return LoopView{}, ErrGraphUnavailable
		}
	}
	return l.view(ctx, id, node.Name, body)
}

func hasRevision(body loopBody, id int64) bool {
	for _, record := range body.History {
		if record.Revision == id {
			return true
		}
	}
	return false
}
