package divoid

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func (c *Client) FindNodes(ctx context.Context, name, nodeType string) ([]loop.Anchor, error) {
	q := url.Values{"name": {name}, "type": {nodeType}, "count": {"500"}, "fields": {nodeFields}}
	nodes := []loop.Anchor{}
	seen := map[int]bool{}
	for {
		var page listingResponse
		if err := c.get(ctx, nodesPath, q, &page); err != nil {
			return nil, err
		}
		for _, row := range page.Result {
			if row.Name == name && row.Type == nodeType {
				nodes = append(nodes, loop.Anchor{ID: row.ID, Name: row.Name, Type: row.Type, Content: row.Content})
				if len(nodes) > 1 {
					return nodes, nil
				}
			}
		}
		if page.Continue == nil {
			return nodes, nil
		}
		if seen[*page.Continue] {
			return nil, fmt.Errorf("nonadvancing node continuation")
		}
		seen[*page.Continue] = true
		q.Set("continue", strconv.Itoa(*page.Continue))
	}
}

func (c *Client) Links(ctx context.Context, id int64) ([]process.Edge, error) {
	q := url.Values{"ids": {strconv.FormatInt(id, 10)}, "count": {"500"}}
	edges := []process.Edge{}
	seen := map[int]bool{}
	for {
		var page struct {
			Result   []process.Edge `json:"result"`
			Continue *int           `json:"continue"`
		}
		if err := c.get(ctx, nodesPath+"/links", q, &page); err != nil {
			return nil, err
		}
		for _, edge := range page.Result {
			if edge.Source == id || edge.Target == id {
				edges = append(edges, edge)
			}
		}
		if page.Continue == nil {
			return edges, nil
		}
		if seen[*page.Continue] {
			return nil, fmt.Errorf("nonadvancing link continuation")
		}
		seen[*page.Continue] = true
		q.Set("continue", strconv.Itoa(*page.Continue))
	}
}

func (c *Client) CreateProcessNode(ctx context.Context, nodeType, name string) (int64, error) {
	return c.createNode(ctx, nodeType, name, 0, true, "process definition", nil)
}

func (c *Client) SetProcessContent(ctx context.Context, id int64, content string) error {
	return c.post(ctx, fmt.Sprintf("/api/nodes/%d/content", id), "application/json; charset=utf-8", []byte(content), nil)
}

func (c *Client) SetProcessTextContent(ctx context.Context, id int64, content string) error {
	return c.post(ctx, fmt.Sprintf("/api/nodes/%d/content", id), "text/markdown; charset=utf-8", []byte(content), nil)
}

func (c *Client) LinkProcessNodes(ctx context.Context, edge process.Edge) error {
	q := url.Values{"linkType": {edge.LinkType}, "context": {edge.Context}}
	body, err := json.Marshal(edge.Target)
	if err != nil {
		return err
	}
	return c.post(ctx, fmt.Sprintf("/api/nodes/%d/links?%s", edge.Source, q.Encode()), "application/json", body, nil)
}

// ListProcesses pages process nodes newest first, narrowed by exact name or name prefix.
func (c *Client) ListProcesses(ctx context.Context, query workflow.ProcessQuery) (workflow.ProcessPage, error) {
	q := url.Values{"type": {"process"}, "fields": {"id,name,rootNodeId,created"}, "sort": {"id"}, "descending": {"true"}, "count": {strconv.Itoa(query.Count)}}
	switch {
	case query.Name != "":
		q.Set("name", query.Name)
	case query.Prefix != "":
		q.Set("name", query.Prefix+"%")
	}
	if query.Continue > 0 {
		q.Set("continue", strconv.Itoa(query.Continue))
	}
	for _, id := range query.IDs {
		q.Add("id", strconv.FormatInt(id, 10))
	}
	var page struct {
		Result []struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			Created string `json:"created"`
			Root    *int64 `json:"rootNodeId"`
		} `json:"result"`
		Continue *int `json:"continue"`
	}
	if err := c.get(ctx, nodesPath, q, &page); err != nil {
		return workflow.ProcessPage{}, err
	}
	rows := make([]workflow.ProcessRow, 0, len(page.Result))
	for _, row := range page.Result {
		if query.Name != "" && row.Name != query.Name || query.Prefix != "" && !strings.HasPrefix(row.Name, query.Prefix) {
			continue
		}
		listed := workflow.ProcessRow{ID: row.ID, Name: row.Name, Created: row.Created}
		if row.Root != nil {
			listed.RootNodeID = *row.Root
		}
		rows = append(rows, listed)
	}
	return workflow.ProcessPage{Rows: rows, Continue: page.Continue}, nil
}
