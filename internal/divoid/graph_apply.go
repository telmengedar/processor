package divoid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"sync"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

type graphApply struct {
	client     *Client
	scope      process.GraphWriteScope
	plan       process.GraphPlan
	report     process.GraphApplyReport
	identities map[string]process.GraphIdentity
	nodes      map[string]loop.Anchor
	allowed    map[string]bool
	updated    map[string]bool
	created    map[string]bool
	verified   map[int64]bool
	readCause  error
}

// ApplyGraph applies one validated scoped plan with confirmed ordered effects.
func (c *Client) ApplyGraph(ctx context.Context, scope process.GraphWriteScope, plan process.GraphPlan) process.GraphApplyReport {
	a := graphApply{client: c, scope: scope, plan: plan, report: process.GraphApplyReport{Status: "REJECTED", Resolved: map[string]int64{}, Operations: []process.GraphOperation{}, Phase: "preflight"}, identities: map[string]process.GraphIdentity{}, nodes: map[string]loop.Anchor{}, allowed: map[string]bool{}, updated: map[string]bool{}, created: map[string]bool{}, verified: map[int64]bool{}}
	if err := plan.Validate(scope); err != nil {
		a.report.Error = err.Error()
		return a.report
	}
	c.applyMu.Lock()
	if c.applyLocks == nil {
		c.applyLocks = map[int64]*sync.Mutex{}
	}
	lock := c.applyLocks[scope.Root]
	if lock == nil {
		lock = &sync.Mutex{}
		c.applyLocks[scope.Root] = lock
	}
	c.applyMu.Unlock()
	lock.Lock()
	defer lock.Unlock()
	root, found, err := c.Node(ctx, scope.Root, nil)
	if err != nil || !found || root.ID != scope.Root {
		a.report.Error = "configured graph root unverified"
		return a.report
	}
	for _, kind := range scope.Types {
		a.allowed[kind] = true
	}
	for _, n := range plan.Nodes {
		a.identities[n.Ref] = process.GraphIdentity{Root: scope.Root, Type: n.Type, Key: n.Key}
	}
	for _, n := range plan.Lookups {
		a.identities[n.Ref] = process.GraphIdentity{Root: scope.Root, Type: n.Type, Key: n.Key}
	}
	for ref, identity := range a.identities {
		node, found, err := c.ResolveScopedIdentity(ctx, scope.Root, identity.Type, identity.Key)
		if err != nil {
			a.report.Error = err.Error()
			if errors.Is(err, ErrScopedIdentityAmbiguous) {
				a.unknown(ref, "identity lookup: "+err.Error())
			} else {
				a.report.Affected = append(a.report.Affected, identity)
			}
			return a.report
		}
		if found {
			if node.ID == scope.Root {
				a.report.Error = "root cannot be an operand"
				return a.report
			}
			a.verified[node.ID] = true
			a.nodes[ref] = node
			a.report.Resolved[ref] = node.ID
		}
	}
	for _, e := range plan.EnsureEdges {
		if !a.presentOrCreate(e.Source) || !a.presentOrCreate(e.Target) {
			a.report.Error = "missing ensure endpoint"
			return a.report
		}
	}
	for _, e := range plan.ReplaceEdges {
		if !a.presentOrCreate(e.Source) || e.Target != nil && !a.presentOrCreate(*e.Target) {
			a.report.Error = "missing replacement endpoint"
			return a.report
		}
	}

	if err := a.checkPairs(ctx); err != nil {
		a.report.Error = err.Error()
		return a.report
	}
	a.report.Status = "FAILED"
	a.report.Phase = "nodes"
	markers := map[string]string{}
	for _, m := range plan.Markers {
		markers[m.Ref] = m.Content
	}
	for _, n := range plan.Nodes {
		current := a.nodes[n.Ref]
		if current.ID == 0 {
			id, err := c.createNode(ctx, n.Type, n.Name, scope.Root, n.SkipEmbedding, "graph node", nil)
			if err != nil {
				recovered, found, readErr := c.ResolveScopedIdentity(ctx, scope.Root, n.Type, n.Key)
				if readErr != nil || !found {
					a.unknown(n.Ref, "create effect unresolved: "+err.Error())
					return a.report
				}
				id = recovered.ID
			}
			current = loop.Anchor{ID: id}
			a.nodes[n.Ref] = current
			a.report.Resolved[n.Ref] = id
			if !a.verifyNode(ctx, n.Ref, n.Name, "", n.SkipEmbedding) {
				message := "create readback mismatch"
				if err != nil {
					message += " after create: " + err.Error()
				}
				a.unknown(n.Ref, message)
				return a.report
			}
			a.report.NodesCreated++
			a.created[n.Ref] = true
		}
		desired := n.Content
		if final, ok := markers[n.Ref]; ok && current.Content == final {
			desired = final
		}
		if !a.setNode(ctx, n.Ref, n.Name, desired, n.SkipEmbedding) {
			return a.report
		}
		a.report.Operations = append(a.report.Operations, process.GraphOperation{Phase: "nodes", Ref: n.Ref, Outcome: "confirmed"})
	}
	a.report.Phase = "ensure"
	for _, e := range plan.EnsureEdges {
		if !a.ensure(ctx, e) {
			return a.report
		}
	}
	for _, e := range plan.ReplaceEdges {
		if e.Target != nil && !a.ensure(ctx, process.GraphEdge{Source: e.Source, Target: *e.Target, LinkType: "Unidirectional", Context: e.Context}) {
			return a.report
		}
	}
	a.report.Phase = "remove"
	for _, e := range plan.ReplaceEdges {
		id := a.nodes[e.Source].ID
		edges, err := c.Links(ctx, id)
		if err != nil {
			a.failed(e.Source, "replacement adjacency unavailable: "+err.Error())
			return a.report
		}
		for _, edge := range edges {
			if !graphSlot(edge, id, e.Context) || e.Target != nil && edge.Target == a.nodes[*e.Target].ID {
				continue
			}
			if !a.remove(ctx, e.Source, edge) {
				return a.report
			}
		}
	}
	for _, e := range plan.RemoveEdges {
		source, target := a.nodes[e.Source].ID, a.nodes[e.Target].ID
		if source == 0 || target == 0 {
			continue
		}
		edge, found, err := a.pair(ctx, source, target)
		if err != nil {
			a.failed(e.Source, "removal adjacency unavailable: "+err.Error())
			return a.report
		}
		if !found {
			continue
		}
		if edge.Source != source || edge.Target != target || edge.Context != e.Context || edge.LinkType != e.LinkType {
			a.failed(e.Source, "removal metadata conflict")
			return a.report
		}
		if !a.remove(ctx, e.Source, edge) {
			return a.report
		}
	}
	for _, d := range plan.DeleteNodes {
		id := a.nodes[d.Ref].ID
		if id == 0 {
			continue
		}
		edges, err := c.Links(ctx, id)
		if err != nil {
			a.failed(d.Ref, "deletion adjacency unavailable: "+err.Error())
			return a.report
		}
		guarded := false
		for _, edge := range edges {
			if err := a.checkEndpoint(ctx, edge.Source); err != nil {
				a.failed(d.Ref, "delete endpoint: "+err.Error())
				return a.report
			}
			if err := a.checkEndpoint(ctx, edge.Target); err != nil {
				a.failed(d.Ref, "delete endpoint: "+err.Error())
				return a.report
			}
			if edge.Source == id && edge.LinkType == "Unidirectional" && edge.Context == d.IfNoOutgoingContext {
				guarded = true
			}
		}
		if guarded {
			a.report.Operations = append(a.report.Operations, process.GraphOperation{Phase: "remove", Ref: d.Ref, Outcome: "guarded"})
			continue
		}
		if err := a.checkEndpoint(ctx, id); err != nil {
			a.failed(d.Ref, "delete endpoint: "+err.Error())
			return a.report
		}
		if err := c.DiscardNode(ctx, id); err != nil {
			a.failed(d.Ref, "delete: "+err.Error())
			return a.report
		}
		absent, readErr := c.confirmGraphNodeAbsent(ctx, id)
		if !absent {
			a.readCause = readErr
			a.failed(d.Ref, "deletion effect unresolved")
			return a.report
		}
		delete(a.nodes, d.Ref)
		a.report.Resolved[d.Ref] = 0
	}
	a.report.Phase = "verify"
	for _, n := range plan.Nodes {
		if a.nodes[n.Ref].ID == 0 {
			continue
		}
		content := n.Content
		if final, ok := markers[n.Ref]; ok && a.nodes[n.Ref].Content == final {
			content = final
		}
		if !a.verifyNode(ctx, n.Ref, n.Name, content, n.SkipEmbedding) {
			a.failed(n.Ref, "final node readback mismatch")
			return a.report
		}
	}
	for _, e := range plan.EnsureEdges {
		if !a.verifyEdge(ctx, e) {
			a.failed(e.Source, "final edge mismatch")
			return a.report
		}
	}
	for _, e := range plan.ReplaceEdges {
		edges, err := c.Links(ctx, a.nodes[e.Source].ID)
		if err != nil {
			a.failed(e.Source, "final replacement readback unavailable: "+err.Error())
			return a.report
		}
		count := 0
		for _, edge := range edges {
			if graphSlot(edge, a.nodes[e.Source].ID, e.Context) {
				if e.Target == nil || edge.Target != a.nodes[*e.Target].ID || edge.LinkType != "Unidirectional" {
					a.failed(e.Source, "final replacement mismatch")
					return a.report
				}
				count++
			}
		}
		if e.Target != nil && count != 1 {
			a.failed(e.Source, "final replacement absent")
			return a.report
		}
	}
	a.report.Phase = "markers"
	for _, m := range plan.Markers {
		n := a.nodes[m.Ref]
		desired := false
		for _, spec := range plan.Nodes {
			if spec.Ref == m.Ref {
				desired = spec.SkipEmbedding
				break
			}
		}
		if !a.setNode(ctx, m.Ref, n.Name, m.Content, desired) {
			return a.report
		}
	}
	for ref := range a.nodes {
		if !a.created[ref] && !a.updated[ref] {
			a.report.NodesUnchanged++
		}
	}
	a.report.Status = "COMPLETED"
	for _, m := range plan.Markers {
		a.report.Operations = append(a.report.Operations, process.GraphOperation{Phase: "markers", Ref: m.Ref, Outcome: "confirmed"})
	}
	return a.report
}

func (c *Client) confirmGraphNodeAbsent(ctx context.Context, id int64) (bool, error) {
	var page struct {
		Result   *[]row `json:"result"`
		Total    *int   `json:"total"`
		Continue *int   `json:"continue"`
	}
	if err := c.get(ctx, nodesPath, url.Values{"id": {strconv.FormatInt(id, 10)}, "fields": {nodeFields}}, &page); err != nil {
		return false, err
	}
	return page.Result != nil && len(*page.Result) == 0 && page.Continue == nil && (page.Total == nil || *page.Total == 0), nil
}

func (a *graphApply) unknown(ref, message string) {
	if a.readCause != nil {
		message += ": " + a.readCause.Error()
		a.readCause = nil
	}
	a.report.Status = "UNKNOWN"
	a.report.Operations = append(a.report.Operations, process.GraphOperation{Phase: a.report.Phase, Ref: ref, Outcome: message})
	a.report.Error = fmt.Sprintf("%s key=%q: %s", a.report.Phase, a.identities[ref].Key, message)
	if identity, ok := a.identities[ref]; ok {
		a.report.Affected = append(a.report.Affected, identity)
	}
}

func (a *graphApply) presentOrCreate(ref string) bool {
	if a.nodes[ref].ID > 0 {
		return true
	}
	for _, n := range a.plan.Nodes {
		if n.Ref == ref {
			return true
		}
	}
	return false
}

func (a *graphApply) checkEndpoint(ctx context.Context, id int64) error {
	if a.verified[id] {
		return nil
	}
	node, found, err := a.client.Node(ctx, id, nil)
	if err != nil {
		return fmt.Errorf("endpoint read: %w", err)
	}
	if !found || node.ID == a.scope.Root || node.RootNodeID != a.scope.Root || !a.allowed[node.Type] {
		return fmt.Errorf("endpoint scope unverified")
	}
	a.verified[id] = true
	return nil
}

func (a *graphApply) verifyNode(ctx context.Context, ref, name, content string, skip bool) bool {
	a.readCause = nil
	id := a.nodes[ref].ID
	var page struct {
		Result []struct {
			row
			SkipEmbedding *bool `json:"skipEmbedding"`
		} `json:"result"`
	}
	err := a.client.get(ctx, nodesPath, url.Values{"id": {strconv.FormatInt(id, 10)}, "fields": {nodeFields + ",skipEmbedding"}}, &page)
	if err != nil || len(page.Result) != 1 {
		a.readCause = err
		return false
	}
	node := page.Result[0]
	identity := a.identities[ref]
	if node.ID != id || node.Type != identity.Type || node.RootNodeID == nil || *node.RootNodeID != identity.Root || node.Name != name || process.Hash(node.Content) != process.Hash(content) || node.SkipEmbedding == nil || *node.SkipEmbedding != skip {
		return false
	}
	a.verified[id] = true
	a.nodes[ref] = loop.Anchor{ID: id, Type: node.Type, RootNodeID: *node.RootNodeID, Name: node.Name, Content: node.Content}
	return true
}

func (a *graphApply) setNode(ctx context.Context, ref, name, content string, skip bool) bool {
	n := a.nodes[ref]
	var page struct {
		Result []struct {
			row
			SkipEmbedding *bool `json:"skipEmbedding"`
		} `json:"result"`
	}
	err := a.client.get(ctx, nodesPath, url.Values{"id": {strconv.FormatInt(n.ID, 10)}, "fields": {nodeFields + ",skipEmbedding"}}, &page)
	if err != nil {
		a.failed(ref, "node metadata unavailable: "+err.Error())
		return false
	}
	if len(page.Result) != 1 {
		a.failed(ref, "node metadata unavailable: expected exactly one row")
		return false
	}
	stored := page.Result[0]
	identity := a.identities[ref]
	if stored.ID != n.ID || stored.RootNodeID == nil || *stored.RootNodeID != identity.Root || stored.Type != identity.Type || stored.SkipEmbedding == nil {
		a.failed(ref, "node scope or metadata unverified")
		return false
	}
	if stored.Name != name {
		if err := a.client.RenameNode(ctx, n.ID, name); err != nil {
			a.failed(ref, "rename: "+err.Error())
			return false
		}
		if !a.verifyNode(ctx, ref, name, stored.Content, *stored.SkipEmbedding) {
			a.failed(ref, "rename readback mismatch")
			return false
		}
		a.updatedNode(ref)
	}
	if stored.Content != content {
		if err := a.client.SetProcessTextContent(ctx, n.ID, content); err != nil {
			a.failed(ref, "content: "+err.Error())
			return false
		}
		if !a.verifyNode(ctx, ref, name, content, *stored.SkipEmbedding) {
			a.failed(ref, "content readback mismatch")
			return false
		}
		a.updatedNode(ref)
	}
	if *stored.SkipEmbedding != skip {
		body, _ := json.Marshal([]map[string]any{{"op": "replace", "path": "/skipEmbedding", "value": skip}})
		if err := a.client.patch(ctx, fmt.Sprintf("%s/%d", nodesPath, n.ID), jsonPatchContentType, body); err != nil {
			a.failed(ref, "embedding: "+err.Error())
			return false
		}
		if !a.verifyNode(ctx, ref, name, content, skip) {
			a.failed(ref, "embedding readback mismatch")
			return false
		}
		a.updatedNode(ref)
	}
	if !a.verifyNode(ctx, ref, name, content, skip) {
		a.failed(ref, "node readback mismatch")
		return false
	}
	return true
}

func (a *graphApply) pair(ctx context.Context, source, target int64) (process.Edge, bool, error) {
	edges, err := a.client.Links(ctx, source)
	if err != nil {
		return process.Edge{}, false, err
	}
	var found process.Edge
	count := 0
	for _, edge := range edges {
		if edge.Source == source && edge.Target == target || edge.Source == target && edge.Target == source {
			found = edge
			count++
		}
	}
	if count > 1 {
		return found, false, fmt.Errorf("duplicate pair")
	}
	return found, count == 1, nil
}

func (a *graphApply) verifyEdge(ctx context.Context, e process.GraphEdge) bool {
	source, target := a.nodes[e.Source].ID, a.nodes[e.Target].ID
	edge, found, err := a.pair(ctx, source, target)
	a.readCause = err
	return err == nil && found && edge.Source == source && edge.Target == target && edge.LinkType == e.LinkType && edge.Context == e.Context
}

func (a *graphApply) ensure(ctx context.Context, e process.GraphEdge) bool {
	source, target := a.nodes[e.Source].ID, a.nodes[e.Target].ID
	if err := a.checkEndpoint(ctx, source); err != nil {
		a.failed(e.Source, "ensure endpoint: "+err.Error())
		return false
	}
	if err := a.checkEndpoint(ctx, target); err != nil {
		a.failed(e.Source, "ensure endpoint: "+err.Error())
		return false
	}
	edge, found, err := a.pair(ctx, source, target)
	if err != nil {
		a.failed(e.Source, "edge adjacency unavailable: "+err.Error())
		return false
	}
	if found && (edge.Source != source || edge.Target != target) {
		a.failed(e.Source, "stored edge orientation conflict")
		return false
	}
	if found && edge.LinkType == e.LinkType && edge.Context == e.Context {
		a.report.Operations = append(a.report.Operations, process.GraphOperation{Phase: a.report.Phase, Ref: e.Source, Target: e.Target, Context: e.Context, Outcome: "unchanged"})
		return true
	}
	desired := process.Edge{Source: source, Target: target, LinkType: e.LinkType, Context: e.Context}
	if found {
		err = a.client.patchGraphEdge(ctx, desired)
	} else {
		err = a.client.LinkProcessNodes(ctx, desired)
	}
	if err != nil {
		a.failed(e.Source, "ensure edge: "+err.Error())
		return false
	}
	if !a.verifyEdge(ctx, e) {
		a.failed(e.Source, "edge effect unresolved")
		return false
	}
	if found {
		a.report.EdgesUpdated++
	} else {
		a.report.EdgesAdded++
	}
	a.report.Operations = append(a.report.Operations, process.GraphOperation{Phase: a.report.Phase, Ref: e.Source, Target: e.Target, Context: e.Context, Outcome: "confirmed"})
	return true
}

func (a *graphApply) remove(ctx context.Context, ref string, edge process.Edge) bool {
	if err := a.checkEndpoint(ctx, edge.Source); err != nil {
		a.failed(ref, "unlink endpoint: "+err.Error())
		return false
	}
	if err := a.checkEndpoint(ctx, edge.Target); err != nil {
		a.failed(ref, "unlink endpoint: "+err.Error())
		return false
	}
	err := a.client.remove(ctx, fmt.Sprintf("%s/%d/links/%d", nodesPath, edge.Source, edge.Target))
	if err != nil {
		a.failed(ref, "unlink: "+err.Error())
		return false
	}
	_, found, readErr := a.pair(ctx, edge.Source, edge.Target)
	if readErr != nil {
		a.failed(ref, "unlink readback: "+readErr.Error())
		return false
	}
	if found {
		a.failed(ref, "unlink effect unresolved")
		return false
	}
	a.report.EdgesRemoved++
	a.report.Operations = append(a.report.Operations, process.GraphOperation{Phase: a.report.Phase, Ref: ref, Outcome: "removed"})
	return true
}

func (c *Client) patchGraphEdge(ctx context.Context, e process.Edge) error {
	body, _ := json.Marshal([]patchOperation{{Op: "replace", Path: "/linkType", Value: e.LinkType}, {Op: "replace", Path: "/context", Value: e.Context}})
	return c.patch(ctx, fmt.Sprintf("%s/%d/links/%d", nodesPath, e.Source, e.Target), "application/json", body)
}

func (a *graphApply) updatedNode(ref string) {
	if !a.created[ref] && !a.updated[ref] {
		a.report.NodesUpdated++
	}
	a.updated[ref] = true
}

func (a *graphApply) checkPairs(ctx context.Context) error {
	ensures := append([]process.GraphEdge{}, a.plan.EnsureEdges...)
	for _, r := range a.plan.ReplaceEdges {
		if r.Target != nil {
			ensures = append(ensures, process.GraphEdge{Source: r.Source, Target: *r.Target, Context: r.Context, LinkType: "Unidirectional"})
		}
	}
	for _, desired := range ensures {
		source, target := a.nodes[desired.Source].ID, a.nodes[desired.Target].ID
		if source == 0 || target == 0 {
			continue
		}
		edge, found, err := a.pair(ctx, source, target)
		if err != nil {
			return err
		}
		if found && (edge.Source != source || edge.Target != target) {
			return fmt.Errorf("stored edge orientation conflict")
		}
	}
	for _, desired := range a.plan.RemoveEdges {
		source, target := a.nodes[desired.Source].ID, a.nodes[desired.Target].ID
		if source == 0 || target == 0 {
			continue
		}
		edge, found, err := a.pair(ctx, source, target)
		if err != nil {
			return err
		}
		if found && (edge.Source != source || edge.Target != target || edge.LinkType != desired.LinkType || edge.Context != desired.Context) {
			return fmt.Errorf("removal metadata conflict")
		}
	}
	return nil
}

func graphSlot(edge process.Edge, source int64, verb string) bool {
	return edge.Source == source && edge.Context == verb
}
func (a *graphApply) failed(ref, message string) {
	if a.readCause != nil {
		message += ": " + a.readCause.Error()
		a.readCause = nil
	}
	a.report.Status = "FAILED"
	a.report.Error = fmt.Sprintf("%s key=%q: %s", a.report.Phase, a.identities[ref].Key, message)
	a.report.Affected = append(a.report.Affected, a.identities[ref])
	a.report.Operations = append(a.report.Operations, process.GraphOperation{Phase: a.report.Phase, Ref: ref, Outcome: message})
}
