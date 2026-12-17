package process

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

type GraphReadScope struct {
	Root     int64 `json:"root"`
	MaxNodes int   `json:"maxNodes"`
}

func (s GraphReadScope) Validate() bool { return s.Root > 0 && s.MaxNodes > 0 }

type GraphListQuery struct {
	Type         string  `json:"type"`
	Name         *string `json:"name,omitempty"`
	LinkedTo     *int64  `json:"linkedTo,omitempty"`
	Path         *string `json:"path,omitempty"`
	IncludeEdges bool    `json:"includeEdges,omitempty"`
}

func (q GraphListQuery) Validate() bool {
	return strings.TrimSpace(q.Type) != "" && utf8.ValidString(q.Type) && (q.Name == nil || utf8.ValidString(*q.Name)) && (q.LinkedTo == nil || *q.LinkedTo > 0) && (q.Path == nil || strings.TrimSpace(*q.Path) != "" && utf8.ValidString(*q.Path))
}

type GraphListEdge struct {
	Source   int64   `json:"sourceId"`
	Target   int64   `json:"targetId"`
	LinkType string  `json:"linkType"`
	Context  *string `json:"context"`
}
type GraphListNode struct {
	ID      int64            `json:"id"`
	Type    string           `json:"type"`
	Name    string           `json:"name"`
	Content string           `json:"content"`
	Edges   *[]GraphListEdge `json:"edges,omitempty"`
}
type GraphListResult struct {
	Nodes []GraphListNode `json:"nodes"`
	Count int             `json:"count"`
}
type GraphLister interface {
	ListGraph(context.Context, GraphReadScope, GraphListQuery) (GraphListResult, error)
}

func (e *Engine) graphList(ctx context.Context, tool Tool, args map[string]any, r *transportRuntime) any {
	refuse := func(code, message string) any { return map[string]any{"ok": false, "error": failure(code, message)} }
	if tool.GraphRead == nil || !tool.GraphRead.Validate() || len(args) != 1 {
		return refuse("scope", "graphList requires authored scope and only query")
	}
	raw, err := json.Marshal(args["query"])
	var q GraphListQuery
	if err != nil || string(raw) == "null" || decode(string(raw), &q) != nil || !q.Validate() {
		return refuse("filter", "invalid graphList query")
	}
	reader, ok := e.Graph.(GraphLister)
	if !ok {
		return refuse("graph_unavailable", "graph lister unavailable")
	}
	result, err := reader.ListGraph(ctx, *tool.GraphRead, q)
	if err != nil {
		return map[string]any{"ok": false, "error": asError(err, "graph_unavailable")}
	}
	value := jsonValue(result)
	if transportBytes(value) > r.limit() {
		return refuse("tool_output_bound", "complete graph listing exceeds transport budget")
	}
	return map[string]any{"ok": true, "value": value}
}

func (q *GraphListQuery) UnmarshalJSON(data []byte) error {
	type query GraphListQuery
	var value query
	if err := decode(string(data), &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, name := range []string{"name", "linkedTo", "path", "includeEdges"} {
		if string(fields[name]) == "null" {
			return failure("filter", "graphList optional fields require typed values")
		}
	}
	*q = GraphListQuery(value)
	return nil
}
