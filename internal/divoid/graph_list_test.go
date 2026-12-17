package divoid

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestGraphListReturnsMoreThanSix(t *testing.T) {
	for _, mode := range []string{"complete", "overflow", "foreignRoot", "foreignType", "duplicate", "missing", "nullContent", "laterError", "cursor", "total"} {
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
					if mode == "nullContent" {
						row["content"] = nil
					}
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
			if mode == "complete" {
				if err != nil || result.Count != 7 || len(result.Nodes) != 7 || calls != 2 || result.Nodes[6].Content != "body" {
					t.Fatalf("%+v %v calls=%d", result, err, calls)
				}
			} else if err == nil || result.Nodes != nil || result.Count != 0 {
				t.Fatalf("partial/unsafe result %+v %v", result, err)
			}
		})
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
