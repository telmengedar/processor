package divoid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/telmengedar/processor/internal/workflow"
)

func TestListProcessesPagesNewestFirstAndFiltersByNameOrPrefix(t *testing.T) {
	t.Parallel()
	var seen []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Query())
		_, _ = w.Write([]byte(`{"result":[{"id":9,"name":"Chat one","rootNodeId":77,"created":"2026-12-01T10:00:00"},{"id":8,"name":"Chat","created":"2026-11-30T10:00:00"},{"id":7,"name":"Other chat"}],"continue":30}`))
	}))
	defer srv.Close()
	client := NewClient(srv.URL, "", srv.Client(), nil)
	page, err := client.ListProcesses(context.Background(), workflow.ProcessQuery{Prefix: "Chat ", Count: 3, Continue: 10})
	if err != nil || len(seen) != 1 {
		t.Fatalf("%v %d", err, len(seen))
	}
	q := seen[0]
	if q["type"][0] != "process" || q["sort"][0] != "id" || q["descending"][0] != "true" || q["count"][0] != "3" || q["continue"][0] != "10" || q["name"][0] != "Chat %" || q["fields"][0] != "id,name,rootNodeId,created" {
		t.Fatalf("query %v", q)
	}
	if len(page.Rows) != 1 || page.Rows[0] != (workflow.ProcessRow{ID: 9, Name: "Chat one", Created: "2026-12-01T10:00:00", RootNodeID: 77}) || page.Continue == nil || *page.Continue != 30 {
		t.Fatalf("prefix page %+v", page)
	}
	page, err = client.ListProcesses(context.Background(), workflow.ProcessQuery{Name: "Chat", Count: 3})
	if err != nil || seen[1]["name"][0] != "Chat" || seen[1].Has("continue") || len(page.Rows) != 1 || page.Rows[0].ID != 8 || page.Rows[0].RootNodeID != 0 {
		t.Fatalf("exact page %+v %v %v", page, err, seen[1])
	}
	page, err = client.ListProcesses(context.Background(), workflow.ProcessQuery{Count: 3})
	if err != nil || seen[2].Has("name") || len(page.Rows) != 3 {
		t.Fatalf("unfiltered page %+v %v", page, err)
	}
}

func TestListProcessesRestrictsToTheGivenIDsKeepingTheTypeFilter(t *testing.T) {
	t.Parallel()
	var seen url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Query()
		_, _ = w.Write([]byte(`{"result":[{"id":9,"name":"Chat one"}]}`))
	}))
	defer srv.Close()
	page, err := NewClient(srv.URL, "", srv.Client(), nil).ListProcesses(context.Background(), workflow.ProcessQuery{IDs: []int64{9, 4}, Count: 2})
	if err != nil || len(page.Rows) != 1 || seen["type"][0] != "process" || len(seen["id"]) != 2 || seen["id"][0] != "9" || seen["id"][1] != "4" {
		t.Fatalf("%+v %v %v", page, err, seen)
	}
}

func TestListProcessesReportsGraphRejection(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer srv.Close()
	if _, err := NewClient(srv.URL, "", srv.Client(), nil).ListProcesses(context.Background(), workflow.ProcessQuery{Count: 1}); err == nil {
		t.Fatal("a failing graph listed as empty")
	}
}
