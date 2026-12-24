package process

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type operatorFixtureStore struct {
	draftGraph
	owners                           map[int64]RegistryNode
	reads, writes, searches, creates int
	statusWrites                     int
	fail                             string
}

func (s *operatorFixtureStore) OperatorRealm() string { return "http://fixture" }

func (s *operatorFixtureStore) OperatorPrincipal(context.Context) (int64, error) { return 7, nil }

func (s *operatorFixtureStore) OperatorNode(_ context.Context, id int64) (RegistryNode, bool, error) {
	s.reads++
	n, ok := s.owners[id]
	if ok {
		n.Anchor = s.nodes[id]
	}
	return n, ok, nil
}

func (s *operatorFixtureStore) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	s.creates++
	if s.fail == "create" {
		return 0, fmt.Errorf("fixture create failure")
	}
	id, err := s.draftGraph.CreateProcessNode(ctx, kind, name)
	n := s.nodes[id]
	n.RootNodeID = root
	s.nodes[id] = n
	s.owners[id] = RegistryNode{Anchor: n, OwnerID: 7, Access: access}
	return id, err
}

func (s *operatorFixtureStore) SetProcessContent(ctx context.Context, id int64, body string) error {
	s.writes++
	if s.fail == "content" {
		return fmt.Errorf("fixture content failure")
	}
	return s.draftGraph.SetProcessContent(ctx, id, body)
}

func (s *operatorFixtureStore) SetProcessTextContent(ctx context.Context, id int64, body string) error {
	return s.SetProcessContent(ctx, id, body)
}

func (s *operatorFixtureStore) LinkProcessNodes(ctx context.Context, e Edge) error {
	if s.fail == "link" {
		return fmt.Errorf("fixture link failure")
	}
	return s.draftGraph.LinkProcessNodes(ctx, e)
}

func (s *operatorFixtureStore) SetTaskStatus(_ context.Context, id int64, status string) error {
	s.statusWrites++
	if s.fail == "status" {
		return fmt.Errorf("fixture lifecycle failure")
	}
	n := s.owners[id]
	n.Status = status
	s.owners[id] = n
	return nil
}

func (s *operatorFixtureStore) FindCapabilities(_ context.Context, query string, root int64, status []string, count int) ([]RegistryNode, error) {
	s.searches++
	rows := []RegistryNode{}
	for id, n := range s.owners {
		if n.Type == "process-capability" && n.RootNodeID == root && slices.Contains(status, n.Status) {
			n.Anchor = s.nodes[id]
			rows = append(rows, n)
		}
	}
	if len(rows) > count {
		rows = rows[:count]
	}
	return rows, nil
}

func (s *operatorFixtureStore) TaskRecords(_ context.Context, kind string, root, target int64, count int, names ...string) ([]RegistryNode, error) {
	rows := []RegistryNode{}
	for id, n := range s.owners {
		if n.Type != kind || n.RootNodeID != root || len(names) > 0 && n.Name != names[0] {
			continue
		}
		linked := false
		for _, edge := range s.edges {
			if edge.Source == id && edge.Target == target || edge.Target == id && edge.Source == target {
				linked = true
			}
		}
		if linked {
			n.Anchor = s.nodes[id]
			rows = append(rows, n)
		}
	}
	if len(rows) > count {
		rows = rows[:count]
	}
	return rows, nil
}

func (s *operatorFixtureStore) NamedRecords(_ context.Context, kind, name string, root int64, status string) ([]RegistryNode, error) {
	rows := []RegistryNode{}
	for id, n := range s.owners {
		if n.Type == kind && n.Name == name && n.RootNodeID == root && n.Status == status && len(rows) < 2 {
			n.Anchor = s.nodes[id]
			rows = append(rows, n)
		}
	}
	return rows, nil
}

func (s *operatorFixtureStore) ToolRegistrations(_ context.Context, root int64) ([]RegistryNode, error) {
	if s.fail == "registrations" {
		return nil, fmt.Errorf("fixture registry failure")
	}
	rows := []RegistryNode{}
	for id, n := range s.owners {
		if n.Type == registrationType && n.RootNodeID == root {
			n.Anchor = s.nodes[id]
			rows = append(rows, n)
		}
	}
	slices.SortFunc(rows, func(a, b RegistryNode) int { return int(a.ID - b.ID) })
	return rows, nil
}

func taskSubmission(name string, args any) completion.Result {
	raw, _ := json.Marshal(args)
	return completion.Result{Calls: []completion.Call{{ID: "submission", Name: name, Arguments: raw}}, Usage: &loop.Usage{InTokens: 4, OutTokens: 2}}
}

func finishCallerTask(t *testing.T, c *TaskController, id string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		task, err := c.lookup(id)
		if err != nil {
			t.Fatal(err)
		}
		task.mu.Lock()
		done := task.done
		changed := task.changed
		task.mu.Unlock()
		if done {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("worker did not terminate")
		}
	}
}
