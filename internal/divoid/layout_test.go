package divoid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"testing"

	"github.com/telmengedar/processor/internal/workflow"
)

func TestFirstLinkedAsksForTheLowestIdNodeOfTheTypeBesideTheNodeWithItsBodyInOneListing(t *testing.T) {
	t.Parallel()
	var seen []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Query())
		_, _ = w.Write([]byte(`{"result":[{"id":14,"content":"{\"version\":1}"}]}`))
	}))
	defer srv.Close()
	node, found, err := NewClient(srv.URL, "", srv.Client(), nil).FirstLinked(context.Background(), "process-layout", 12)
	if err != nil || !found || node != (workflow.LinkedNode{ID: 14, Content: `{"version":1}`}) || len(seen) != 1 {
		t.Fatalf("%+v %v %v with %d requests", node, found, err, len(seen))
	}
	q := seen[0]
	if q.Get("type") != "process-layout" || q.Get("linkedto") != "12" || q.Get("sort") != "id" || q.Get("descending") != "false" || q.Get("count") != "1" || q.Get("fields") != "id,content" || q.Has("rootNodeId") {
		t.Fatalf("query %v", q)
	}
}

func TestFirstLinkedReturnsTheLowestIdRowTheGraphOrdersFirstWhateverTheCreationOrder(t *testing.T) {
	t.Parallel()
	for name, ids := range map[string][]int{"ascending": {20, 30}, "descending": {30, 20}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			rows := append([]int(nil), ids...)
			sort.Ints(rows)
			if q.Get("descending") == "true" {
				sort.Sort(sort.Reverse(sort.IntSlice(rows)))
			}
			count, _ := strconv.Atoi(q.Get("count"))
			body := `{"result":[`
			for i, id := range rows[:min(count, len(rows))] {
				if i > 0 {
					body += ","
				}
				body += `{"id":` + strconv.Itoa(id) + `}`
			}
			_, _ = w.Write([]byte(body + `]}`))
		}))
		node, found, err := NewClient(srv.URL, "", srv.Client(), nil).FirstLinked(context.Background(), "process-layout", 12)
		srv.Close()
		if err != nil || !found || node.ID != 20 {
			t.Errorf("%s: %+v %v %v", name, node, found, err)
		}
	}
}

func TestFirstLinkedReportsNoRowAsNotFoundAndAFailingGraphAsAnError(t *testing.T) {
	t.Parallel()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"result":[]}`)) }))
	defer empty.Close()
	if _, found, err := NewClient(empty.URL, "", empty.Client(), nil).FirstLinked(context.Background(), "process-layout", 12); found || err != nil {
		t.Fatalf("empty listing: %v %v", found, err)
	}
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer failing.Close()
	if _, found, err := NewClient(failing.URL, "", failing.Client(), nil).FirstLinked(context.Background(), "process-layout", 12); found || err == nil {
		t.Fatalf("failing listing: %v %v", found, err)
	}
}
