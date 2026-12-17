package divoid

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestProcessLinksPaginateAndPreserveNativeDirectionAndContext(t *testing.T) {
	t.Parallel()
	calls := 0
	contextText := `{"kind":"process-transition", "default":true}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/nodes/links" || r.URL.Query().Get("ids") != "71" || r.URL.Query().Get("count") != "500" {
			t.Fatal(r.URL.String())
		}
		if calls == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"result": []process.Edge{{Source: 72, Target: 71, LinkType: "Unidirectional", Context: contextText}}, "continue": 500})
		} else {
			if r.URL.Query().Get("continue") != "500" {
				t.Fatal("cursor missing")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": []process.Edge{{Source: 71, Target: 73, LinkType: "Unidirectional", Context: contextText}}})
		}
	}))
	defer srv.Close()
	edges, err := NewClient(srv.URL, "", srv.Client(), nil).Links(context.Background(), 71)
	if err != nil || calls != 2 || len(edges) != 2 || edges[0].Source != 72 || edges[1].Source != 71 || edges[0].Context != contextText {
		t.Fatalf("edges=%+v err=%v", edges, err)
	}
}

func TestProcessNameLookupFiltersWildcardMatchesAcrossPages(t *testing.T) {
	t.Parallel()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("name") != "Chat_%" || r.URL.Query().Get("type") != "process" {
			t.Fatal("missing name/type")
		}
		if calls == 1 {
			_, _ = w.Write([]byte(`{"result":[{"id":1,"type":"process","name":"Chat noise"}],"continue":500}`))
		} else {
			_, _ = w.Write([]byte(`{"result":[{"id":9,"type":"process","name":"Chat_%"}]}`))
		}
	}))
	defer srv.Close()
	nodes, err := NewClient(srv.URL, "", srv.Client(), nil).FindNodes(context.Background(), "Chat_%", "process")
	if err != nil || len(nodes) != 1 || nodes[0].ID != 9 || calls != 2 {
		t.Fatalf("%+v %v", nodes, err)
	}
}

func TestProcessLinkPublicationSendsDirectedMetadataAndBareTarget(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var target int64
		if json.NewDecoder(r.Body).Decode(&target) != nil || target != 82 || r.URL.Path != "/api/nodes/81/links" || r.URL.Query().Get("linkType") != "Unidirectional" || r.URL.Query().Get("context") != `{"kind":"process-transition","default":true}` {
			t.Fatal("incorrect native link publication")
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	err := NewClient(srv.URL, "", srv.Client(), nil).LinkProcessNodes(context.Background(), process.Edge{Source: 81, Target: 82, LinkType: "Unidirectional", Context: `{"kind":"process-transition","default":true}`})
	if err != nil {
		t.Fatal(err)
	}
}

func TestScopedIdentityLookupRootTypeAndDelimiter(t *testing.T) {
	for _, name := range []string{"Job category 1", "Job category 1 — label — suffix"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodGet || r.URL.Query().Get("rootNodeId") != "7" || r.URL.Query().Get("type") != "category" || len(r.URL.Query()["name"]) != 2 {
					t.Errorf("unsafe query: %s %s", r.Method, r.URL)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": []map[string]any{
					{"id": 1, "rootNodeId": 7, "type": "category", "name": "Job category 17 — collision"},
					{"id": 2, "rootNodeId": 7, "type": "category", "name": name, "content": "body"},
				}})
			}))
			defer srv.Close()
			node, found, err := NewClient(srv.URL, "", srv.Client(), nil).ResolveScopedIdentity(context.Background(), 7, "category", "Job category 1")
			if err != nil || !found || node.ID != 2 || node.RootNodeID != 7 || node.Type != "category" || node.Name != name || node.Content != "body" || calls != 1 {
				t.Fatalf("%+v %v %v calls=%d", node, found, err, calls)
			}
		})
	}
}

func TestScopedIdentityLookupDuplicateAcrossPages(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			_, _ = w.Write([]byte(`{"result":[{"id":1,"rootNodeId":7,"type":"category","name":"key"}],"continue":500}`))
			return
		}
		if r.URL.Query().Get("continue") != "500" {
			t.Error("missing cursor")
		}
		_, _ = w.Write([]byte(`{"result":[{"id":2,"rootNodeId":7,"type":"category","name":"key — renamed"}]}`))
	}))
	defer srv.Close()
	node, found, err := NewClient(srv.URL, "", srv.Client(), nil).ResolveScopedIdentity(context.Background(), 7, "category", "key")
	if calls != 2 || found || node.ID != 0 || !errors.Is(err, ErrScopedIdentityAmbiguous) {
		t.Fatalf("%+v %v %v calls=%d", node, found, err, calls)
	}
}

func TestScopedIdentityLookupPaginationFailure(t *testing.T) {
	for _, mode := range []string{"error", "repeat", "backward", "missing", "null", "total", "foreignRoot", "foreignType", "duplicateRow"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					_, _ = w.Write([]byte(`{"result":[{"id":1,"rootNodeId":7,"type":"category","name":"key"}],"continue":500}`))
					return
				}
				switch mode {
				case "error":
					w.WriteHeader(500)
				case "repeat":
					_, _ = w.Write([]byte(`{"result":[{"id":2,"rootNodeId":7,"type":"category","name":"other"}],"continue":500}`))
				case "backward":
					_, _ = w.Write([]byte(`{"result":[],"continue":1}`))
				case "missing":
					_, _ = w.Write([]byte(`{}`))
				case "null":
					_, _ = w.Write([]byte(`{"result":null}`))
				case "total":
					_, _ = w.Write([]byte(`{"result":[],"total":3}`))
				case "foreignRoot":
					_, _ = w.Write([]byte(`{"result":[{"id":2,"rootNodeId":8,"type":"category","name":"other"}]}`))
				case "foreignType":
					_, _ = w.Write([]byte(`{"result":[{"id":2,"rootNodeId":7,"type":"other","name":"other"}]}`))
				case "duplicateRow":
					_, _ = w.Write([]byte(`{"result":[{"id":1,"rootNodeId":7,"type":"category","name":"key"}]}`))
				}
			}))
			defer srv.Close()
			node, found, err := NewClient(srv.URL, "", srv.Client(), nil).ResolveScopedIdentity(context.Background(), 7, "category", "key")
			if calls != 2 || err == nil || found || node.ID != 0 {
				t.Fatalf("%+v %v %v calls=%d", node, found, err, calls)
			}
		})
	}
}

func TestScopedIdentityLookupRejectsInvalidKey(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; t.Error("invalid identity reached HTTP") }))
	defer srv.Close()
	client := NewClient(srv.URL, "", srv.Client(), nil)
	for _, key := range []string{"", " ", "key%", "key_", "key — label", "key\x00", "key\n", string([]byte{255})} {
		_, found, err := client.ResolveScopedIdentity(context.Background(), 7, "category", key)
		if err == nil || found {
			t.Fatalf("invalid key accepted: %q", key)
		}
	}
	for _, root := range []int64{0, -1} {
		if _, _, err := client.ResolveScopedIdentity(context.Background(), root, "category", "key"); err == nil {
			t.Error("invalid root accepted")
		}
	}
	if _, _, err := client.ResolveScopedIdentity(context.Background(), 7, "", "key"); err == nil {
		t.Error("empty type accepted")
	}
	if calls != 0 {
		t.Fatal(calls)
	}
}

func TestScopedIdentityLookupIsReadOnly(t *testing.T) {
	for _, name := range []string{"key&rootNodeId=8?\\ #+", "absent"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodGet || r.URL.Path != "/api/nodes" || len(r.URL.Query()["rootNodeId"]) != 1 || r.URL.Query().Get("rootNodeId") != "7" || r.URL.Query().Get("type") != "category&other=1" || len(r.URL.Query()["name"]) != 2 {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				_, _ = w.Write([]byte(`{"result":[],"total":0}`))
			}))
			defer srv.Close()
			_, found, err := NewClient(srv.URL, "", srv.Client(), nil).ResolveScopedIdentity(context.Background(), 7, "category&other=1", name)
			if calls != 1 || found || err != nil {
				t.Fatalf("found=%v err=%v calls=%d", found, err, calls)
			}
		})
	}
}

func TestScopedIdentityLookupUniqueOnLaterPage(t *testing.T) {
	calls := 0
	key := "key&rootNodeId=8?\\ #+"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Query().Get("rootNodeId") != "7" || r.URL.Query().Get("type") != "category" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if calls == 1 {
			_, _ = w.Write([]byte(`{"result":[{"id":1,"rootNodeId":7,"type":"category","name":"other"}],"total":2,"continue":500}`))
			return
		}
		if r.URL.Query().Get("continue") != "500" {
			t.Error("missing cursor")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": []map[string]any{{"id": 2, "rootNodeId": 7, "type": "category", "name": key}}, "total": 2})
	}))
	defer srv.Close()
	node, found, err := NewClient(srv.URL, "", srv.Client(), nil).ResolveScopedIdentity(context.Background(), 7, "category", key)
	if calls != 2 || !found || err != nil || node.ID != 2 || node.Name != key {
		t.Fatalf("%+v %v %v calls=%d", node, found, err, calls)
	}
}

func TestScopedIdentityPreservesAllowedBackslashKey(t *testing.T) {
	for _, key := range []string{`a\b`, `a\`, `a\\b`} {
		t.Run(key, func(t *testing.T) {
			name := key + " — label"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Fatalf("unexpected mutation: %s", r.Method)
				}
				result := []map[string]any{}
				for _, pattern := range r.URL.Query()["name"] {
					prefix := strings.HasSuffix(pattern, "%")
					if prefix {
						pattern = strings.TrimSuffix(pattern, "%")
					}
					runes := []rune(pattern)
					literal := []rune{}
					for i := 0; i < len(runes); i++ {
						if runes[i] == '\\' && i+1 < len(runes) {
							i++
						}
						literal = append(literal, runes[i])
					}
					decoded := string(literal)
					if name == decoded || prefix && strings.HasPrefix(name, decoded) {
						result = []map[string]any{{"id": int64(101), "rootNodeId": int64(7), "type": "entity", "name": name, "content": "existing"}}
						break
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": result, "total": len(result)})
			}))
			defer srv.Close()
			node, found, err := NewClient(srv.URL, "", srv.Client(), nil).ResolveScopedIdentity(context.Background(), 7, "entity", key)
			if err != nil || !found || node.ID != 101 {
				t.Fatalf("literal identity missed: found=%v err=%v id=%d", found, err, node.ID)
			}
		})
	}
}
