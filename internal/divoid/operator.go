package divoid

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"net/url"
	"slices"
	"strconv"
)

func (c *Client) OperatorRealm() string { return c.baseURL }
func (c *Client) OperatorPrincipal(ctx context.Context) (int64, error) {
	var user struct {
		ID          int64    `json:"id"`
		Enabled     bool     `json:"enabled"`
		Permissions []string `json:"permissions"`
	}
	if err := c.get(ctx, "/api/users/me", nil, &user); err != nil {
		return 0, err
	}
	if user.ID <= 0 || !user.Enabled || !slices.Contains(user.Permissions, "read") || !slices.Contains(user.Permissions, "write") {
		return 0, fmt.Errorf("configured Graph principal is unavailable")
	}
	return user.ID, nil
}

type operatorRow struct {
	ID      int64           `json:"id"`
	Type    string          `json:"type"`
	Name    string          `json:"name"`
	Content string          `json:"content"`
	Root    *int64          `json:"rootNodeId"`
	Owner   *int64          `json:"ownerId"`
	Access  json.RawMessage `json:"access"`
	Status  string          `json:"status"`
}

const operatorFields = "id,type,name,content,rootNodeId,ownerId,access,status"

func (n operatorRow) registry() (process.RegistryNode, error) {
	access, ok := nodeAccess(n.Access)
	if !ok || n.Owner == nil || *n.Owner <= 0 {
		return process.RegistryNode{}, fmt.Errorf("Graph did not return selected ownership/access metadata")
	}
	root := int64(0)
	if n.Root != nil {
		root = *n.Root
	}
	return process.RegistryNode{Anchor: loop.Anchor{ID: n.ID, Type: n.Type, Name: n.Name, Content: n.Content, RootNodeID: root}, OwnerID: *n.Owner, Access: access, Status: n.Status}, nil
}
func (c *Client) OperatorNode(ctx context.Context, id int64) (process.RegistryNode, bool, error) {
	var page struct {
		Result []operatorRow `json:"result"`
	}
	if err := c.get(ctx, nodesPath, url.Values{"id": {strconv.FormatInt(id, 10)}, "fields": {operatorFields}, "count": {"1"}}, &page); err != nil {
		return process.RegistryNode{}, false, err
	}
	for _, row := range page.Result {
		if row.ID == id {
			n, err := row.registry()
			return n, err == nil, err
		}
	}
	return process.RegistryNode{}, false, nil
}
func (c *Client) FindCapabilities(ctx context.Context, query string, root int64, status []string, count int) ([]process.RegistryNode, error) {
	if count < 1 || count > 6 {
		return nil, fmt.Errorf("invalid descriptor count")
	}
	q := url.Values{"query": {query}, "rootNodeId": {strconv.FormatInt(root, 10)}, "type": {"process-capability"}, "status": status, "count": {strconv.Itoa(count)}, "fields": {operatorFields}}
	var page struct {
		Result []operatorRow `json:"result"`
	}
	if err := c.get(ctx, nodesPath, q, &page); err != nil {
		return nil, err
	}
	rows := []process.RegistryNode{}
	for _, row := range page.Result {
		if len(rows) >= count {
			break
		}
		n, err := row.registry()
		if err != nil {
			return nil, err
		}
		rows = append(rows, n)
	}
	return rows, nil
}
func (c *Client) CreateTaskNode(ctx context.Context, kind, name string, root int64, access int) (int64, error) {
	skipEmbedding := kind != "process-capability" && kind != "capability-gap"
	return c.createNode(ctx, kind, name, root, skipEmbedding, "operator namespace record", &access)
}
func (c *Client) SetTaskStatus(ctx context.Context, id int64, status string) error {
	body, _ := json.Marshal([]map[string]any{{"op": "replace", "path": "/status", "value": status}})
	return c.patch(ctx, fmt.Sprintf("/api/nodes/%d", id), "application/json", body)
}

func (c *Client) TaskRecords(ctx context.Context, kind string, root, target int64, count int, names ...string) ([]process.RegistryNode, error) {
	if count < 1 || count > 3 {
		return nil, fmt.Errorf("invalid control evidence count")
	}
	q := url.Values{"type": {kind}, "rootNodeId": {strconv.FormatInt(root, 10)}, "linkedto": {strconv.FormatInt(target, 10)}, "count": {strconv.Itoa(count)}, "fields": {operatorFields}}
	if len(names) > 1 {
		return nil, fmt.Errorf("invalid control record name filter")
	}
	if len(names) == 1 {
		q.Set("name", names[0])
	}
	return c.controlRows(ctx, q, count)
}

// NamedRecords returns at most two records of exactly this type, name, root and status.
func (c *Client) NamedRecords(ctx context.Context, kind, name string, root int64, status string) ([]process.RegistryNode, error) {
	q := url.Values{"type": {kind}, "name": {name}, "rootNodeId": {strconv.FormatInt(root, 10)}, "status": {status}, "count": {"2"}, "fields": {operatorFields}}
	return c.controlRows(ctx, q, 2)
}

func (c *Client) controlRows(ctx context.Context, q url.Values, count int) ([]process.RegistryNode, error) {
	var page struct {
		Result   json.RawMessage `json:"result"`
		Continue *int            `json:"continue"`
		Total    *int            `json:"total"`
	}
	var raw json.RawMessage
	if err := c.get(ctx, nodesPath, q, &raw); err != nil {
		return nil, err
	}
	if process.DecodeOperatorJSON(raw, &page) != nil {
		return nil, fmt.Errorf("control evidence envelope is malformed")
	}

	if len(page.Result) == 0 || string(page.Result) == "null" || page.Total == nil || *page.Total < 0 || page.Continue != nil && *page.Continue < 0 {
		return nil, fmt.Errorf("control evidence envelope is incomplete")
	}
	var results []operatorRow
	if json.Unmarshal(page.Result, &results) != nil || results == nil || *page.Total < len(results) {
		return nil, fmt.Errorf("control evidence result is not a valid complete array")
	}
	if len(results) < count && (page.Continue != nil || *page.Total > len(results)) {
		return nil, fmt.Errorf("control evidence lookup was incomplete")
	}
	rows := []process.RegistryNode{}
	for _, row := range results {
		if len(rows) >= count {
			break
		}
		n, err := row.registry()
		if err != nil {
			return nil, err
		}
		rows = append(rows, n)
	}
	return rows, nil
}

// ToolRegistrations returns every tool registration under the root, whatever its status, paged to completion.
func (c *Client) ToolRegistrations(ctx context.Context, root int64) ([]process.RegistryNode, error) {
	q := url.Values{"type": {"process-tool-registration"}, "rootNodeId": {strconv.FormatInt(root, 10)}, "sort": {"id"}, "count": {"500"}, "fields": {operatorFields}}
	rows := []process.RegistryNode{}
	err := c.graphListPages(ctx, nodesPath, q, func(raw json.RawMessage) error {
		var row operatorRow
		if json.Unmarshal(raw, &row) != nil {
			return listError("listing_incomplete", "invalid registration row")
		}
		n, err := row.registry()
		if err != nil {
			return err
		}
		rows = append(rows, n)
		return nil
	})
	return rows, err
}
