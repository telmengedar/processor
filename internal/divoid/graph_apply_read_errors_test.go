package divoid

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

func TestGraphApplyReadFailuresPreserveOperationKeyCause(t *testing.T) {
	for _, operation := range []string{"replacement adjacency", "removal adjacency", "deletion adjacency", "final replacement", "node metadata", "edge adjacency", "unlink readback", "node readback", "edge readback"} {
		t.Run(operation, func(t *testing.T) {
			_, c := newApplyFixture(t)
			ctx := context.Background()
			scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
			seed := c.ApplyGraph(ctx, scope, applyPlan())
			if seed.Status != "COMPLETED" {
				t.Fatal(seed)
			}
			plan := process.GraphPlan{Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}}
			a := graphApply{client: c, scope: scope, report: process.GraphApplyReport{Status: "FAILED", Phase: operation}, identities: map[string]process.GraphIdentity{"a": {Root: 7, Type: "entity", Key: "a"}, "b": {Root: 7, Type: "entity", Key: "b"}}, nodes: map[string]loop.Anchor{"a": {ID: 101}, "b": {ID: 102}}, allowed: map[string]bool{"entity": true}, verified: map[int64]bool{101: true, 102: true}}
			base := c.httpClient.Transport
			if base == nil {
				base = http.DefaultTransport
			}
			reads := 0
			c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodGet {
					reads++
					return &http.Response{StatusCode: 500, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("read-side sentinel")), Request: r}, nil
				}
				return base.RoundTrip(r)
			})
			switch operation {
			case "replacement adjacency", "final replacement":
				plan.ReplaceEdges = []process.GraphReplacement{{Source: "a", Context: "about"}}
			case "removal adjacency":
				plan.RemoveEdges = []process.GraphEdge{{Source: "a", Target: "b", Context: "about", LinkType: "Unidirectional"}}
			case "deletion adjacency":
				plan.DeleteNodes = []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "derived-from"}}
			}
			if operation == "replacement adjacency" || operation == "removal adjacency" || operation == "deletion adjacency" || operation == "final replacement" {
				if operation == "removal adjacency" {
					plan.Lookups = append(plan.Lookups, process.GraphLookup{Ref: "b", Type: "entity", Key: "b"})
				}
				if operation == "final replacement" {
					plan.ReplaceEdges = []process.GraphReplacement{{Source: "a", Context: "absent"}}
				}
				calls := 0
				c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == "/api/nodes/links" {
						calls++
						if (operation != "removal adjacency" && operation != "final replacement") || calls == 2 {
							reads++
							return &http.Response{StatusCode: 500, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("read-side sentinel")), Request: r}, nil
						}
					}
					return base.RoundTrip(r)
				})
				report := c.ApplyGraph(ctx, scope, plan)
				a.report = report
			} else {
				switch operation {
				case "node metadata":
					a.setNode(ctx, "a", "a — A", "a body", false)
				case "edge adjacency":
					a.ensure(ctx, process.GraphEdge{Source: "a", Target: "b", LinkType: "Unidirectional", Context: "about"})
				case "unlink readback":
					a.remove(ctx, "a", process.Edge{Source: 101, Target: 102, LinkType: "Unidirectional", Context: "about"})
				case "node readback":
					if !a.verifyNode(ctx, "a", "a — A", "a body", false) {
						a.failed("a", "node readback failed")
					}
				case "edge readback":
					if !a.verifyEdge(ctx, process.GraphEdge{Source: "a", Target: "b", LinkType: "Unidirectional", Context: "about"}) {
						a.failed("a", "edge readback failed")
					}

				}
			}
			if reads == 0 || a.report.Status != "FAILED" || !strings.Contains(a.report.Error, "read-side sentinel") || !strings.Contains(a.report.Error, `key="a"`) || len(a.report.Operations) == 0 || !strings.Contains(a.report.Operations[len(a.report.Operations)-1].Outcome, "read-side sentinel") {
				t.Fatalf("diagnostic missing for %s: %+v reads=%d", operation, a.report, reads)
			}
		})
	}
}

func TestGraphApplyDeleteFailuresPreserveOperationKeyCause(t *testing.T) {
	for _, stage := range []string{"delete", "readback"} {
		t.Run(stage, func(t *testing.T) {
			f, c := newApplyFixture(t)
			ctx := context.Background()
			scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
			seed := c.ApplyGraph(ctx, scope, applyPlan())
			if seed.Status != "COMPLETED" {
				t.Fatal(seed)
			}
			base := c.httpClient.Transport
			if base == nil {
				base = http.DefaultTransport
			}
			deleted, readBack := false, false
			cause := stage + "-side sentinel"
			c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodDelete && r.URL.Path == "/api/nodes/101" {
					deleted = true
					if stage == "delete" {
						return &http.Response{StatusCode: 500, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(cause)), Request: r}, nil
					}
				}
				if deleted && r.Method == http.MethodGet && r.URL.Path == "/api/nodes" && r.URL.Query().Get("id") == "101" {
					readBack = true
					if stage == "readback" {
						return &http.Response{StatusCode: 500, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(cause)), Request: r}, nil
					}
				}
				return base.RoundTrip(r)
			})
			p := process.GraphPlan{Nodes: []process.GraphNode{{Ref: "b", Type: "entity", Key: "b", Name: "b", Content: "b body"}}, Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}, DeleteNodes: []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "derived-from"}}, Markers: []process.GraphMarker{{Ref: "b", Content: "FINAL"}}}
			report := c.ApplyGraph(ctx, scope, p)
			if !deleted || stage == "readback" && (!readBack || f.nodes[101] != nil) || stage == "delete" && f.nodes[101] == nil {
				t.Fatalf("scenario not reached: %+v deleted=%v readback=%v", report, deleted, readBack)
			}
			if report.Status != "FAILED" || !strings.Contains(report.Error, cause) || !strings.Contains(report.Error, "500") || !strings.Contains(report.Error, `key="a"`) || !strings.Contains(report.Error, "delet") || len(report.Operations) == 0 || !strings.Contains(report.Operations[len(report.Operations)-1].Outcome, cause) || f.nodes[102]["content"] == "FINAL" {
				t.Fatalf("delete diagnostic or marker failure: %+v", report)
			}
		})
	}
}

func TestGraphApplyEndpointReadFailuresPreserveCause(t *testing.T) {
	for _, operation := range []string{"delete", "replace"} {
		t.Run(operation, func(t *testing.T) {
			f, c := newApplyFixture(t)
			ctx := context.Background()
			scope := process.GraphWriteScope{Root: 7, Types: []string{"entity"}}
			seed := c.ApplyGraph(ctx, scope, applyPlan())
			if seed.Status != "COMPLETED" {
				t.Fatal(seed)
			}
			base := c.httpClient.Transport
			if base == nil {
				base = http.DefaultTransport
			}
			endpointRead := false
			c.httpClient.Transport = applyTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodGet && r.URL.Path == "/api/nodes" && r.URL.Query().Get("id") == "102" {
					endpointRead = true
					return &http.Response{StatusCode: 500, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("endpoint-side sentinel")), Request: r}, nil
				}
				return base.RoundTrip(r)
			})
			p := process.GraphPlan{Lookups: []process.GraphLookup{{Ref: "a", Type: "entity", Key: "a"}}}
			if operation == "delete" {
				p.DeleteNodes = []process.GraphDeletion{{Ref: "a", IfNoOutgoingContext: "derived-from"}}
			} else {
				p.ReplaceEdges = []process.GraphReplacement{{Source: "a", Context: "about"}}
			}
			writes := len(f.writes)
			report := c.ApplyGraph(ctx, scope, p)
			if !endpointRead || report.Status != "FAILED" || !strings.Contains(report.Error, "endpoint-side sentinel") || !strings.Contains(report.Error, "500") || !strings.Contains(report.Error, `key="a"`) || len(report.Operations) == 0 || !strings.Contains(report.Operations[len(report.Operations)-1].Outcome, "endpoint-side sentinel") || len(f.writes) != writes || f.nodes[101] == nil || len(f.edges) != 1 {
				t.Fatalf("endpoint diagnostic missing: %+v read=%v", report, endpointRead)
			}
		})
	}
}
