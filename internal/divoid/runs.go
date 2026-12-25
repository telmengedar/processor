package divoid

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

// ProcessRunNodeType is the graph node type every process run record is filed as.
const ProcessRunNodeType = "process-run"

// WriteProcessRun files one run record under its root with its status set at creation and links it to the process revision; a non-zero id beside an error means the record stays without its link.
func (c *Client) WriteProcessRun(ctx context.Context, run workflow.RunWrite) (int64, error) {
	id, err := c.createFrom(ctx, createNodeRequest{Type: ProcessRunNodeType, Name: run.Name, RootNodeID: run.Root, SkipEmbedding: true, Status: run.Status}, "process run node")
	if err != nil {
		return 0, err
	}
	if err := c.SetProcessContent(ctx, id, string(run.Content)); err != nil {
		c.discardShell(context.WithoutCancel(ctx), id)
		return 0, fmt.Errorf("divoid: set process run content: %w", err)
	}
	err = c.linkProcessRun(ctx, id, run)
	if err == nil || !run.LinkRequired {
		return id, err
	}
	if _, found, readErr := c.nodeRow(ctx, run.Process, nil, "id"); readErr == nil && !found {
		return id, err
	}
	c.discardShell(context.WithoutCancel(ctx), id)
	return 0, err
}

// CompleteProcessRun replaces the body of a started run, then sets its status, then links it unless no process is named.
func (c *Client) CompleteProcessRun(ctx context.Context, id int64, run workflow.RunWrite) error {
	if err := c.SetProcessContent(ctx, id, string(run.Content)); err != nil {
		return fmt.Errorf("divoid: set process run content: %w", err)
	}
	if err := c.SetTaskStatus(ctx, id, run.Status); err != nil {
		return fmt.Errorf("divoid: set process run status: %w", err)
	}
	return c.linkProcessRun(ctx, id, run)
}

func (c *Client) linkProcessRun(ctx context.Context, id int64, run workflow.RunWrite) error {
	if run.Process <= 0 {
		return nil
	}
	if err := c.LinkProcessNodes(ctx, process.Edge{Source: id, Target: run.Process, LinkType: "Unidirectional", Context: "ran"}); err != nil {
		return fmt.Errorf("divoid: link process run node: %w", err)
	}
	return nil
}

// ListProcessRuns pages run nodes under the root newest first with their status, narrowed by exact name, status, linked process and creation window.
func (c *Client) ListProcessRuns(ctx context.Context, query workflow.RunQuery) (workflow.RunPage, error) {
	q := url.Values{"type": {ProcessRunNodeType}, "rootNodeId": {strconv.FormatInt(query.Root, 10)}, "fields": {"id,name,content,status"}, "sort": {"id"}, "descending": {"true"}, "count": {strconv.Itoa(query.Count)}}
	if query.Name != "" {
		q.Set("name", query.Name)
	}
	switch query.Status {
	case "":
	case workflow.StatusUnknown:
		q.Set("nostatus", "true")
	default:
		q.Set("status", query.Status)
	}
	if query.Process > 0 {
		q.Set("linkedto", strconv.FormatInt(query.Process, 10))
	}
	if query.From != "" {
		q.Set("createdFrom", query.From)
	}
	if query.To != "" {
		q.Set("createdTo", query.To)
	}
	if query.Continue > 0 {
		q.Set("continue", strconv.Itoa(query.Continue))
	}
	var page struct {
		Result   []row `json:"result"`
		Continue *int  `json:"continue"`
	}
	if err := c.get(ctx, nodesPath, q, &page); err != nil {
		return workflow.RunPage{}, err
	}
	rows := make([]workflow.RunRow, 0, len(page.Result))
	for _, listed := range page.Result {
		rows = append(rows, workflow.RunRow{Name: listed.Name, Content: listed.Content, Status: listed.Status})
	}
	return workflow.RunPage{Rows: rows, Continue: page.Continue}, nil
}
