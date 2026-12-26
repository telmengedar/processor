package divoid

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/telmengedar/processor/internal/workflow"
)

var _ workflow.ExpiryStore = (*Client)(nil)

const graphTimeLayout = "2006-01-02T15:04:05"

// ListExpiredProcessRuns reads every run record node under root created before the given time, without content.
func (c *Client) ListExpiredProcessRuns(ctx context.Context, root int64, before time.Time) ([]workflow.RunNode, error) {
	q := url.Values{"type": {workflow.ProcessRunNodeType}, "rootNodeId": {strconv.FormatInt(root, 10)}, "createdTo": {before.UTC().Format(time.RFC3339)}, "fields": {"id,type,name,rootNodeId,created"}, "sort": {"id"}, "count": {"500"}}
	nodes := []workflow.RunNode{}
	cursor := 0
	for {
		var page struct {
			Result []struct {
				ID      int64  `json:"id"`
				Type    string `json:"type"`
				Name    string `json:"name"`
				Root    int64  `json:"rootNodeId"`
				Created string `json:"created"`
			} `json:"result"`
			Continue *int `json:"continue"`
		}
		if err := c.get(ctx, nodesPath, q, &page); err != nil {
			return nil, err
		}
		for _, listed := range page.Result {
			nodes = append(nodes, workflow.RunNode{ID: listed.ID, Type: listed.Type, Name: listed.Name, Root: listed.Root, Created: graphTime(listed.Created)})
		}
		if page.Continue == nil {
			return nodes, nil
		}
		if *page.Continue <= cursor {
			return nil, fmt.Errorf("divoid: nonadvancing expired run continuation")
		}
		cursor = *page.Continue
		q.Set("continue", strconv.Itoa(cursor))
	}
}

// DeleteProcessRun removes a run record node; a node the graph no longer has is not an error.
func (c *Client) DeleteProcessRun(ctx context.Context, id int64) error {
	err := c.remove(ctx, fmt.Sprintf("/api/nodes/%d", id))
	if err == nil {
		return nil
	}
	if _, found, readErr := c.nodeRow(ctx, id, nil, "id"); readErr == nil && !found {
		return nil
	}
	return fmt.Errorf("divoid: delete process run node: %w", err)
}

func graphTime(value string) time.Time {
	if at, err := time.Parse(time.RFC3339, value); err == nil {
		return at
	}
	at, _ := time.Parse(graphTimeLayout, value)
	return at
}
