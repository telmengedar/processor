package divoid

import (
	"context"
	"net/url"
	"strconv"

	"github.com/telmengedar/processor/internal/workflow"
)

// FirstLinked returns the lowest-id node of nodeType linked to a node, in either direction, with its body, in one listing.
func (c *Client) FirstLinked(ctx context.Context, nodeType string, linked int64) (workflow.LinkedNode, bool, error) {
	q := url.Values{"type": {nodeType}, "linkedto": {strconv.FormatInt(linked, 10)}, "fields": {"id,content"}, "sort": {"id"}, "descending": {"false"}, "count": {"1"}}
	var page listingResponse
	if err := c.get(ctx, nodesPath, q, &page); err != nil {
		return workflow.LinkedNode{}, false, err
	}
	if len(page.Result) == 0 {
		return workflow.LinkedNode{}, false, nil
	}
	return workflow.LinkedNode{ID: page.Result[0].ID, Content: page.Result[0].Content}, true, nil
}
