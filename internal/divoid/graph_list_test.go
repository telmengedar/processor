package divoid

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestGraphListReturnsMoreThanSix(t *testing.T) {
	for _, mode := range []string{"complete", "overflow", "foreignRoot", "foreignType", "duplicate", "missing", "nullContent", "absentContent", "laterError", "cursor", "total"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" || r.URL.Query().Get("rootNodeId") != "7" || r.URL.Query().Get("type") != "topic" {
					t.Errorf("unsafe request %s %s", r.Method, r.URL)
				}
				if mode == "missing" {
					_, _ = w.Write([]byte(`{}`))
					return
				}
				second := r.URL.Query().Has("continue")
				if second && mode == "laterError" {
					w.WriteHeader(500)
					return
				}
				rows := []map[string]any{}
				start, end := 1, 4
				if second {
					start, end = 5, 7
				}
				for id := start; id <= end; id++ {
					row := map[string]any{"id": id, "rootNodeId": 7, "type": "topic", "name": "name", "content": "body"}
					if mode == "foreignRoot" {
						row["rootNodeId"] = 8
					}
					if mode == "foreignType" {
						row["type"] = "other"
					}
					if mode == "duplicate" {
						row["id"] = 1
					}
					if mode == "nullContent" && id == 3 {
						row["content"] = nil
					}
					if mode == "absentContent" && id == 3 {
						delete(row, "content")
					}
					maps.DeleteFunc(row, func(field string, _ any) bool {
						return !slices.Contains(strings.Split(r.URL.Query().Get("fields"), ","), field)
					})
					rows = append(rows, row)
				}
				page := map[string]any{"result": rows, "total": 7}
				if !second || mode == "cursor" {
					page["continue"] = 500
				}
				if mode == "total" {
					page["total"] = 8
				}
				_ = json.NewEncoder(w).Encode(page)
			}))
			defer srv.Close()
			max := 7
			if mode == "overflow" {
				max = 6
			}
			result, err := NewClient(srv.URL, "", srv.Client(), nil).ListGraph(context.Background(), process.GraphReadScope{Root: 7, MaxNodes: max}, process.GraphListQuery{Type: "topic"})
			switch mode {
			case "complete", "nullContent", "absentContent":
				if err != nil || result.Count != 7 || len(result.Nodes) != 7 || calls != 2 {
					t.Fatalf("%+v %v calls=%d", result, err, calls)
				}
				for i, node := range result.Nodes {
					want := "body"
					if i == 2 && mode != "complete" {
						want = ""
					}
					if node.ID != int64(i+1) || node.Content != want {
						t.Fatalf("row %d: %+v, want content %q", i, node, want)
					}
				}
			default:
				if err == nil || result.Nodes != nil || result.Count != 0 {
					t.Fatalf("partial/unsafe result %+v %v", result, err)
				}
			}
		})
	}
}

func TestGraphListStillRefusesARowWithoutIdentityOrWithNonTextContent(t *testing.T) {
	for _, broken := range []string{"noID", "noType", "noName", "noRoot", "numberContent"} {
		t.Run(broken, func(t *testing.T) {
			rows := []map[string]any{
				{"id": 1, "rootNodeId": 7, "type": "topic", "name": "healthy", "content": "body"},
				{"id": 2, "rootNodeId": 7, "type": "topic", "name": "broken", "content": "body"},
			}
			switch broken {
			case "noID":
				delete(rows[1], "id")
			case "noType":
				delete(rows[1], "type")
			case "noName":
				delete(rows[1], "name")
			case "noRoot":
				delete(rows[1], "rootNodeId")
			case "numberContent":
				rows[1]["content"] = 5
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"result": rows, "total": 2})
			}))
			defer srv.Close()
			result, err := NewClient(srv.URL, "", srv.Client(), nil).ListGraph(context.Background(), process.GraphReadScope{Root: 7, MaxNodes: 7}, process.GraphListQuery{Type: "topic"})
			var typed *process.Error
			if !errors.As(err, &typed) || typed.Code != "listing_incomplete" || result.Nodes != nil || result.Count != 0 {
				t.Fatalf("unsafe row accepted or wrong failure: %+v %v", result, err)
			}
		})
	}
}

func TestANodeLeftWithoutContentIsListedAndHealedByTheNextApply(t *testing.T) {
	f, c := newApplyFixture(t)
	f.nodes[101] = map[string]any{"id": int64(101), "type": "entity", "name": "a — A", "rootNodeId": int64(7), "skipEmbedding": false}
	ctx := context.Background()
	name := "a — A"
	list := func() process.GraphListResult {
		t.Helper()
		result, err := c.ListGraph(ctx, process.GraphReadScope{Root: 7, MaxNodes: 7}, process.GraphListQuery{Type: "entity", Name: &name})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := list()
	if before.Count != 1 || before.Nodes[0].ID != 101 || before.Nodes[0].Content != "" {
		t.Fatalf("half-written node not listed as empty: %+v", before)
	}
	report := c.ApplyGraph(ctx, process.GraphWriteScope{Root: 7, Types: []string{"entity"}}, process.GraphPlan{Nodes: []process.GraphNode{{Ref: "a", Type: "entity", Key: "a", Name: name, Content: "a body"}}})
	if report.Status != "COMPLETED" || report.NodesCreated != 0 || report.NodesUpdated != 1 {
		t.Fatalf("not healed in place: %+v", report)
	}
	after := list()
	if after.Count != 1 || after.Nodes[0].ID != 101 || after.Nodes[0].Content != "a body" {
		t.Fatalf("healed listing: %+v", after)
	}
}

func TestGraphListRequestedEdges(t *testing.T) {
	for _, include := range []bool{false, true} {
		t.Run(map[bool]string{false: "without", true: "with"}[include], func(t *testing.T) {
			edgeCalls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Query().Has("id") {
					t.Errorf("foreign body/mutation request: %s %s", r.Method, r.URL)
				}
				if r.URL.Path == "/api/nodes/links" {
					edgeCalls++
					if edgeCalls == 1 {
						_, _ = w.Write([]byte(`{"result":[{"sourceId":1,"targetId":999,"linkType":"None","context":null}],"continue":500,"total":2}`))
					} else {
						_, _ = w.Write([]byte(`{"result":[{"sourceId":998,"targetId":1,"linkType":"Unidirectional","context":"about"}],"total":2}`))
					}
					return
				}
				_, _ = w.Write([]byte(`{"result":[{"id":1,"type":"fact","name":"f","content":"","rootNodeId":7}],"total":1}`))
			}))
			defer srv.Close()
			result, err := NewClient(srv.URL, "", srv.Client(), nil).ListGraph(context.Background(), process.GraphReadScope{Root: 7, MaxNodes: 10}, process.GraphListQuery{Type: "fact", IncludeEdges: include})
			if err != nil || result.Count != 1 {
				t.Fatalf("%+v %v", result, err)
			}
			if include {
				context := "about"
				expected := []process.GraphListEdge{
					{Source: 1, Target: 999, LinkType: "None", Context: nil},
					{Source: 998, Target: 1, LinkType: "Unidirectional", Context: &context},
				}
				if edgeCalls != 2 || result.Nodes[0].Edges == nil || !reflect.DeepEqual(*result.Nodes[0].Edges, expected) {
					t.Fatalf("incident metadata differs: got %+v, want %+v", result.Nodes[0].Edges, expected)
				}
			} else if edgeCalls != 0 || result.Nodes[0].Edges != nil {
				t.Fatal("unrequested adjacency")
			}
		})
	}
}

func TestGraphListExactNameAndFilters(t *testing.T) {
	for _, name := range []string{"%_&", ""} {
		t.Run(name, func(t *testing.T) {
			linked := int64(44)
			path := "1>about&rootNodeId=8"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if q.Get("rootNodeId") != "7" || q.Get("type") != "fact" || q.Get("linkedto") != "44" || q.Get("path") != path {
					t.Errorf("filters %s", r.URL)
				}
				if name != "" && q.Has("name") {
					t.Error("wildcard name forwarded")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": []map[string]any{{"id": 1, "rootNodeId": 7, "type": "fact", "name": name, "content": ""}, {"id": 2, "rootNodeId": 7, "type": "fact", "name": "other", "content": ""}}, "total": 2})
			}))
			defer srv.Close()
			result, err := NewClient(srv.URL, "", srv.Client(), nil).ListGraph(context.Background(), process.GraphReadScope{Root: 7, MaxNodes: 1}, process.GraphListQuery{Type: "fact", Name: &name, LinkedTo: &linked, Path: &path})
			if err != nil || result.Count != 1 || result.Nodes[0].Name != name {
				t.Fatalf("%+v %v", result, err)
			}
		})
	}
}

func TestGraphListIncompleteEdgesFailWithoutRows(t *testing.T) {
	for _, body := range []string{`{}`, `{"result":[{"sourceId":1,"targetId":2,"linkType":"None"}]}`, `{"result":[{"sourceId":2,"targetId":3,"linkType":"None","context":null}]}`, `{"result":[],"total":1}`} {
		t.Run(body, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/nodes/links" {
					_, _ = w.Write([]byte(body))
					return
				}
				_, _ = w.Write([]byte(`{"result":[{"id":1,"rootNodeId":7,"type":"fact","name":"f","content":""}]}`))
			}))
			defer srv.Close()
			result, err := NewClient(srv.URL, "", srv.Client(), nil).ListGraph(context.Background(), process.GraphReadScope{Root: 7, MaxNodes: 7}, process.GraphListQuery{Type: "fact", IncludeEdges: true})
			if err == nil || result.Nodes != nil {
				t.Fatalf("partial edges %+v %v", result, err)
			}
		})
	}
}

func TestGraphListEdgesBelongToEachListedRow(t *testing.T) {
	requests := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Query().Has("id") {
			t.Errorf("unexpected body/mutation request: %s %s", r.Method, r.URL)
		}
		if r.URL.Path == "/api/nodes/links" {
			id := r.URL.Query().Get("ids")
			requests = append(requests, id)
			switch id {
			case "1":
				_, _ = w.Write([]byte(`{"result":[]}`))
			case "2":
				_, _ = w.Write([]byte(`{"result":[{"sourceId":2,"targetId":901,"linkType":"Unidirectional","context":"second-row"}]}`))
			case "3":
				_, _ = w.Write([]byte(`{"result":[{"sourceId":902,"targetId":3,"linkType":"Bidirectional","context":"third-row"}]}`))
			default:
				t.Errorf("wrong row requested: %s", id)
			}
			return
		}
		_, _ = w.Write([]byte(`{"result":[{"id":1,"rootNodeId":7,"type":"fact","name":"first","content":""},{"id":2,"rootNodeId":7,"type":"fact","name":"second","content":""},{"id":3,"rootNodeId":7,"type":"fact","name":"third","content":""}],"total":3}`))
	}))
	defer srv.Close()
	result, err := NewClient(srv.URL, "", srv.Client(), nil).ListGraph(context.Background(), process.GraphReadScope{Root: 7, MaxNodes: 3}, process.GraphListQuery{Type: "fact", IncludeEdges: true})
	if err != nil || result.Count != 3 || len(result.Nodes) != 3 {
		t.Fatalf("listing failed instead of per-row adjacency: %+v %v", result, err)
	}
	second, third := "second-row", "third-row"
	expected := [][]process.GraphListEdge{{}, {{Source: 2, Target: 901, LinkType: "Unidirectional", Context: &second}}, {{Source: 902, Target: 3, LinkType: "Bidirectional", Context: &third}}}
	for i, node := range result.Nodes {
		if node.ID != int64(i+1) || node.Edges == nil || !reflect.DeepEqual(*node.Edges, expected[i]) {
			t.Fatalf("row %d wrong adjacency: %+v", node.ID, node.Edges)
		}
	}
	if !reflect.DeepEqual(requests, []string{"1", "2", "3"}) {
		t.Fatalf("per-row request identities: %v", requests)
	}
}

func TestGraphListDuplicateNativePairFailsWithoutRows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/nodes/links" {
			_, _ = w.Write([]byte(`{"result":[{"sourceId":1,"targetId":2,"linkType":"Unidirectional","context":"a"},{"sourceId":2,"targetId":1,"linkType":"Unidirectional","context":"a"}],"total":2}`))
			return
		}
		_, _ = w.Write([]byte(`{"result":[{"id":1,"rootNodeId":7,"type":"fact","name":"f","content":""}],"total":1}`))
	}))
	defer srv.Close()
	result, err := NewClient(srv.URL, "", srv.Client(), nil).ListGraph(context.Background(), process.GraphReadScope{Root: 7, MaxNodes: 1}, process.GraphListQuery{Type: "fact", IncludeEdges: true})
	var typed *process.Error
	if !errors.As(err, &typed) || typed.Code != "listing_incomplete" || !strings.Contains(typed.Message, "duplicate edge") || result.Nodes != nil || result.Count != 0 {
		t.Fatalf("duplicate pair accepted or wrong failure: %+v %v", result, err)
	}
}

func TestGraphListNonadvancingCursorFailsAtSecondPage(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 2 {
			t.Error("requested page after nonadvancing cursor")
			w.WriteHeader(500)
			return
		}
		if calls == 1 {
			if r.URL.Query().Has("continue") {
				t.Error("unexpected initial cursor")
			}
			_, _ = w.Write([]byte(`{"result":[{"id":1,"rootNodeId":7,"type":"fact","name":"one","content":""}],"continue":500}`))
			return
		}
		if r.URL.Query().Get("continue") != "500" {
			t.Error("second page cursor missing")
		}
		_, _ = w.Write([]byte(`{"result":[{"id":2,"rootNodeId":7,"type":"fact","name":"two","content":""}],"continue":500}`))
	}))
	defer srv.Close()
	result, err := NewClient(srv.URL, "", srv.Client(), nil).ListGraph(context.Background(), process.GraphReadScope{Root: 7, MaxNodes: 10}, process.GraphListQuery{Type: "fact"})
	var typed *process.Error
	if calls != 2 || !errors.As(err, &typed) || typed.Code != "listing_incomplete" || !strings.Contains(typed.Message, "nonadvancing listing cursor") || result.Nodes != nil || result.Count != 0 {
		t.Fatalf("wrong cursor failure boundary: calls=%d result=%+v err=%v", calls, result, err)
	}
}
