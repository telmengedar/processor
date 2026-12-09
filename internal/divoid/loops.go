package divoid

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"

	"github.com/telmengedar/processor/internal/workflow"
)

const (
	namePath = "/name"
	nameOp   = "replace"
)

// CreateRootedNode creates a node of nodeType under root without embedding it.
func (c *Client) CreateRootedNode(ctx context.Context, root int64, nodeType, name string) (int64, error) {
	return c.createNode(ctx, nodeType, name, root, true, "workflow node", nil)
}

// RenameNode replaces the name of one node.
func (c *Client) RenameNode(ctx context.Context, id int64, name string) error {
	body, err := json.Marshal([]patchOperation{{Op: nameOp, Path: namePath, Value: name}})
	if err != nil {
		return fmt.Errorf("divoid: encode name patch: %w", err)
	}
	if err := c.patch(ctx, fmt.Sprintf("%s/%d", nodesPath, id), jsonPatchContentType, body); err != nil {
		return fmt.Errorf("divoid: rename node %d: %w", id, err)
	}
	return nil
}

// DiscardNode deletes one node.
func (c *Client) DiscardNode(ctx context.Context, id int64) error {
	return c.remove(ctx, fmt.Sprintf("%s/%d", nodesPath, id))
}

// ListLoops pages loop nodes under the root newest first with their content, narrowed by exact name.
func (c *Client) ListLoops(ctx context.Context, query workflow.LoopQuery) (workflow.LoopPage, error) {
	q := url.Values{"type": {workflow.LoopNodeType}, "rootNodeId": {strconv.FormatInt(query.Root, 10)}, "fields": {"id,name,content"}, "sort": {"id"}, "descending": {"true"}, "count": {strconv.Itoa(query.Count)}}
	if query.Name != "" {
		q.Set("name", query.Name)
	}
	if query.Continue > 0 {
		q.Set("continue", strconv.Itoa(query.Continue))
	}
	var page listingResponse
	if err := c.get(ctx, nodesPath, q, &page); err != nil {
		return workflow.LoopPage{}, err
	}
	rows := make([]workflow.LoopRow, 0, len(page.Result))
	for _, listed := range page.Result {
		if query.Name == "" || listed.Name == query.Name {
			rows = append(rows, workflow.LoopRow{ID: listed.ID, Name: listed.Name, Content: listed.Content})
		}
	}
	return workflow.LoopPage{Rows: rows, Continue: page.Continue}, nil
}
