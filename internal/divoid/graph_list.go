package divoid

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/telmengedar/processor/internal/process"
)

func listError(code, message string) error { return &process.Error{Code: code, Message: message} }

// ListGraph returns a complete bounded read under the authored result root.
func (c *Client) ListGraph(ctx context.Context, scope process.GraphReadScope, query process.GraphListQuery) (process.GraphListResult, error) {
	empty := process.GraphListResult{}
	if !scope.Validate() || !query.Validate() {
		return empty, listError("filter", "invalid graph listing scope or query")
	}
	q := url.Values{"rootNodeId": {strconv.FormatInt(scope.Root, 10)}, "type": {query.Type}, "fields": {"id,type,name,content,rootNodeId"}, "sort": {"id"}, "count": {"500"}}
	if query.Name != nil && !strings.ContainsAny(*query.Name, "%_\\") {
		q.Set("name", *query.Name)
	}
	if query.LinkedTo != nil {
		q.Set("linkedto", strconv.FormatInt(*query.LinkedTo, 10))
	}
	if query.Path != nil {
		q.Set("path", *query.Path)
	}
	nodes := []process.GraphListNode{}
	seen := map[int64]bool{}
	err := c.graphListPages(ctx, nodesPath, q, func(raw json.RawMessage) error {
		var n struct {
			ID      *int64  `json:"id"`
			Type    *string `json:"type"`
			Name    *string `json:"name"`
			Content *string `json:"content"`
			Root    *int64  `json:"rootNodeId"`
		}
		if json.Unmarshal(raw, &n) != nil || n.ID == nil || *n.ID <= 0 || n.Type == nil || n.Name == nil || n.Content == nil || n.Root == nil || seen[*n.ID] {
			return listError("listing_incomplete", "invalid or duplicate node row")
		}
		seen[*n.ID] = true
		if *n.Root != scope.Root || *n.Type != query.Type {
			return listError("scope", "graph row outside authored root or requested type")
		}
		if query.Name != nil && *n.Name != *query.Name {
			return nil
		}
		if len(nodes) == scope.MaxNodes {
			return listError("listing_limit", "graph listing exceeds authored maximum")
		}
		nodes = append(nodes, process.GraphListNode{ID: *n.ID, Type: *n.Type, Name: *n.Name, Content: *n.Content})
		return nil
	})
	if err != nil {
		return empty, err
	}
	if query.IncludeEdges {
		for i := range nodes {
			edges := []process.GraphListEdge{}
			pairs := map[[2]int64]bool{}
			err = c.graphListPages(ctx, nodesPath+"/links", url.Values{"ids": {strconv.FormatInt(nodes[i].ID, 10)}, "count": {"500"}}, func(raw json.RawMessage) error {
				var fields map[string]json.RawMessage
				if json.Unmarshal(raw, &fields) != nil {
					return listError("listing_incomplete", "invalid edge row")
				}
				for _, key := range []string{"sourceId", "targetId", "linkType", "context"} {
					if _, ok := fields[key]; !ok {
						return listError("listing_incomplete", "missing edge metadata")
					}
				}
				var edge process.GraphListEdge
				if json.Unmarshal(raw, &edge) != nil || edge.Source <= 0 || edge.Target <= 0 || edge.LinkType == "" || string(fields["linkType"]) == "null" || edge.Source != nodes[i].ID && edge.Target != nodes[i].ID {
					return listError("listing_incomplete", "invalid incident edge")
				}
				pair := [2]int64{edge.Source, edge.Target}
				if pair[0] > pair[1] {
					pair[0], pair[1] = pair[1], pair[0]
				}
				if pairs[pair] {
					return listError("listing_incomplete", "duplicate edge")
				}
				pairs[pair] = true
				edges = append(edges, edge)
				return nil
			})
			if err != nil {
				return empty, err
			}
			nodes[i].Edges = &edges
		}
	}
	return process.GraphListResult{Nodes: nodes, Count: len(nodes)}, nil
}

func (c *Client) graphListPages(ctx context.Context, path string, q url.Values, accept func(json.RawMessage) error) error {
	cursor, received := 0, 0
	var total *int
	for {
		var page struct {
			Result   *[]json.RawMessage `json:"result"`
			Continue *int               `json:"continue"`
			Total    *int               `json:"total"`
		}
		if err := c.get(ctx, path, q, &page); err != nil {
			return fmt.Errorf("graph listing: %w", err)
		}
		if page.Result == nil {
			return listError("listing_incomplete", "missing listing result")
		}
		if page.Total != nil {
			if *page.Total < 0 || total != nil && *total != *page.Total {
				return listError("listing_incomplete", "inconsistent listing total")
			}
			total = page.Total
		}
		received += len(*page.Result)
		for _, raw := range *page.Result {
			if err := accept(raw); err != nil {
				return err
			}
		}
		if page.Continue == nil {
			if total != nil && *total != received {
				return listError("listing_incomplete", "incomplete listing")
			}
			return nil
		}
		if *page.Continue <= cursor || len(*page.Result) == 0 {
			return listError("listing_incomplete", "nonadvancing listing cursor")
		}
		cursor = *page.Continue
		q.Set("continue", strconv.Itoa(cursor))
	}
}
