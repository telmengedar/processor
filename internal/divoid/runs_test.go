package divoid

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/workflow"
)

type exchange struct{ method, path, query, contentType, body string }

func recordingServer(t *testing.T, respond func(exchange) (int, string)) (*Client, func() []exchange) {
	t.Helper()
	var mu sync.Mutex
	var seen []exchange
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		e := exchange{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Content-Type"), string(body)}
		mu.Lock()
		seen = append(seen, e)
		mu.Unlock()
		status, reply := respond(e)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", srv.Client(), nil), func() []exchange {
		mu.Lock()
		defer mu.Unlock()
		return append([]exchange(nil), seen...)
	}
}

func TestWriteProcessRunCreatesTheNodeUnderTheRootFillsItAndLinksItToTheRevision(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(e exchange) (int, string) {
		if e.path == "/api/nodes" {
			return http.StatusOK, `{"id":55}`
		}
		return http.StatusOK, ``
	})
	id, err := client.WriteProcessRun(context.Background(), workflow.RunWrite{Root: 77, Name: "run-x", Status: "completed", Content: []byte(`{"runId":"x"}`), Process: 5})
	got := seen()
	if err != nil || id != 55 || len(got) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
	if got[0].method != "POST" || got[0].path != "/api/nodes" || got[0].body != `{"type":"process-run","name":"run-x","rootNodeId":77,"skipEmbedding":true,"status":"completed"}` {
		t.Fatalf("create %+v", got[0])
	}
	if got[1].path != "/api/nodes/55/content" || got[1].contentType != "application/json; charset=utf-8" || got[1].body != `{"runId":"x"}` {
		t.Fatalf("content %+v", got[1])
	}
	query, _ := url.ParseQuery(got[2].query)
	if got[2].path != "/api/nodes/55/links" || got[2].body != "5" || query.Get("linkType") != "Unidirectional" || query.Get("context") != "ran" {
		t.Fatalf("link %+v", got[2])
	}
	for _, e := range got {
		if e.method == "PATCH" {
			t.Fatalf("status written after creation: %+v", e)
		}
	}
}

func TestWriteProcessRunLinksNothingForARunThatNeverLoaded(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(e exchange) (int, string) { return http.StatusOK, `{"id":55}` })
	if _, err := client.WriteProcessRun(context.Background(), workflow.RunWrite{Root: 77, Name: "n", Status: "failed", Content: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	for _, e := range seen() {
		if strings.HasSuffix(e.path, "/links") {
			t.Fatalf("linked %+v", e)
		}
	}
	if len(seen()) != 2 {
		t.Fatalf("%+v", seen())
	}
}

func TestWriteProcessRunRemovesTheShellWhenItsContentCannotBeSet(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(e exchange) (int, string) {
		switch {
		case e.path == "/api/nodes":
			return http.StatusOK, `{"id":55}`
		case strings.HasSuffix(e.path, "/content"):
			return http.StatusInternalServerError, `down`
		}
		return http.StatusOK, ``
	})
	if id, err := client.WriteProcessRun(context.Background(), workflow.RunWrite{Root: 77, Name: "n", Content: []byte(`{}`), Process: 5}); err == nil || id != 0 {
		t.Fatalf("a failed content write reported id %d, error %v", id, err)
	}
	got := seen()
	if last := got[len(got)-1]; last.method != "DELETE" || last.path != "/api/nodes/55" {
		t.Fatalf("shell not removed: %+v", got)
	}
}

func TestWriteProcessRunReportsAFailedLink(t *testing.T) {
	t.Parallel()
	client, _ := recordingServer(t, func(e exchange) (int, string) {
		switch {
		case e.path == "/api/nodes":
			return http.StatusOK, `{"id":55}`
		case strings.HasSuffix(e.path, "/links"):
			return http.StatusInternalServerError, `down`
		}
		return http.StatusOK, ``
	})
	if id, err := client.WriteProcessRun(context.Background(), workflow.RunWrite{Root: 77, Name: "n", Status: "failed", Content: []byte(`{}`), Process: 5}); err == nil || id != 55 {
		t.Fatalf("a failed link reported id %d, error %v", id, err)
	}
}

func TestWriteProcessRunThatRequiresItsLinkRemovesTheRecordOfAnExistingProcessItCannotLink(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		status  int
		listing string
		kept    int64
	}{
		{"the process exists", http.StatusOK, `{"result":[{"id":5}]}`, 0},
		{"the process cannot be read", http.StatusInternalServerError, `down`, 0},
		{"there is no such process", http.StatusOK, `{"result":[]}`, 55},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			client, seen := recordingServer(t, func(e exchange) (int, string) {
				switch {
				case e.path == "/api/nodes" && e.method == http.MethodGet:
					return c.status, c.listing
				case e.path == "/api/nodes":
					return http.StatusOK, `{"id":55}`
				case strings.HasSuffix(e.path, "/links"):
					return http.StatusNotFound, `refused`
				}
				return http.StatusOK, ``
			})
			id, err := client.WriteProcessRun(context.Background(), workflow.RunWrite{Root: 77, Name: "n", Status: "running", Content: []byte(`{}`), Process: 5, LinkRequired: true})
			var removed, asked bool
			for _, e := range seen() {
				removed = removed || e.method == http.MethodDelete && e.path == "/api/nodes/55"
				asked = asked || e.method == http.MethodGet && strings.Contains(e.query, "id=5")
			}
			if err == nil || id != c.kept || !asked || removed != (c.kept == 0) {
				t.Fatalf("id %d, error %v, asked %v, removed %v", id, err, asked, removed)
			}
		})
	}
}

func TestCompleteProcessRunReplacesTheContentThenTheStatusThenLinksTheRevision(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(exchange) (int, string) { return http.StatusOK, `` })
	err := client.CompleteProcessRun(context.Background(), 55, workflow.RunWrite{Status: "failed", Content: []byte(`{"runId":"x"}`), Process: 5})
	got := seen()
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
	if got[0].method != "POST" || got[0].path != "/api/nodes/55/content" || got[0].body != `{"runId":"x"}` {
		t.Fatalf("content %+v", got[0])
	}
	if got[1].method != "PATCH" || got[1].path != "/api/nodes/55" || got[1].body != `[{"op":"replace","path":"/status","value":"failed"}]` {
		t.Fatalf("status %+v", got[1])
	}
	if got[2].path != "/api/nodes/55/links" || got[2].body != "5" {
		t.Fatalf("link %+v", got[2])
	}
}

func TestCompleteProcessRunAddsNoLinkWhenNoProcessIsNamed(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(exchange) (int, string) { return http.StatusOK, `` })
	if err := client.CompleteProcessRun(context.Background(), 55, workflow.RunWrite{Status: "completed", Content: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if got := seen(); len(got) != 2 || got[1].method != "PATCH" {
		t.Fatalf("%+v", got)
	}
}

func TestCompleteProcessRunLeavesTheStatusAndTheNodeWhenTheContentIsRefused(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(exchange) (int, string) { return http.StatusInternalServerError, `down` })
	if err := client.CompleteProcessRun(context.Background(), 55, workflow.RunWrite{Status: "completed", Content: []byte(`{}`), Process: 5}); err == nil {
		t.Fatal("a failed content write reported success")
	}
	if got := seen(); len(got) != 1 || got[0].path != "/api/nodes/55/content" {
		t.Fatalf("%+v", got)
	}
}

func TestCompleteProcessRunReportsARefusedStatusAndAddsNoLink(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(e exchange) (int, string) {
		if e.method == "PATCH" {
			return http.StatusInternalServerError, `down`
		}
		return http.StatusOK, ``
	})
	if err := client.CompleteProcessRun(context.Background(), 55, workflow.RunWrite{Status: "completed", Content: []byte(`{}`), Process: 5}); err == nil {
		t.Fatal("a failed status write reported success")
	}
	if got := seen(); len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestWriteProcessRunWritesNothingMoreWhenTheGraphRefusesTheCreate(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(e exchange) (int, string) { return http.StatusBadRequest, `refused` })
	if id, err := client.WriteProcessRun(context.Background(), workflow.RunWrite{Root: 77, Name: "n", Status: "failed", Content: []byte(`{}`), Process: 5}); err == nil || id != 0 {
		t.Fatalf("a refused create reported id %d, error %v", id, err)
	}
	if got := seen(); len(got) != 1 {
		t.Fatalf("a run without a node was followed by more requests: %+v", got)
	}
}

func TestListProcessRunsAsksForTheRootsRunsNewestFirstWithTheirBodies(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(e exchange) (int, string) {
		return http.StatusOK, `{"result":[{"id":9,"name":"run-a","content":"{\"runId\":\"a\"}","status":"failed"},{"id":8,"name":"run-b"}],"continue":30}`
	})
	page, err := client.ListProcessRuns(context.Background(), workflow.RunQuery{Root: 77, Name: "run-a", Status: "failed", Process: 5, From: "2026-12-01T00:00:00Z", To: "2026-12-09T00:00:00Z", Count: 2, Continue: 10})
	if err != nil || len(seen()) != 1 {
		t.Fatalf("%v %+v", err, seen())
	}
	q, _ := url.ParseQuery(seen()[0].query)
	want := map[string]string{"type": "process-run", "rootNodeId": "77", "name": "run-a", "status": "failed", "linkedto": "5", "createdFrom": "2026-12-01T00:00:00Z", "createdTo": "2026-12-09T00:00:00Z", "count": "2", "continue": "10", "sort": "id", "descending": "true", "fields": "id,name,content,status"}
	for key, value := range want {
		if q.Get(key) != value {
			t.Errorf("%s = %q, want %q", key, q.Get(key), value)
		}
	}
	if len(page.Rows) != 2 || page.Rows[0] != (workflow.RunRow{Name: "run-a", Content: `{"runId":"a"}`, Status: "failed"}) || page.Continue == nil || *page.Continue != 30 {
		t.Fatalf("page %+v", page)
	}
	if _, err := client.ListProcessRuns(context.Background(), workflow.RunQuery{Root: 77, Count: 1}); err != nil {
		t.Fatal(err)
	}
	q, _ = url.ParseQuery(seen()[1].query)
	if q.Has("name") || q.Has("status") || q.Has("linkedto") || q.Has("createdFrom") || q.Has("createdTo") || q.Has("continue") {
		t.Fatalf("open query carried filters: %v", q)
	}
}

func TestListProcessRunsReportsAFailingGraphInsteadOfAnEmptyPage(t *testing.T) {
	t.Parallel()
	client, _ := recordingServer(t, func(e exchange) (int, string) { return http.StatusInternalServerError, `down` })
	if _, err := client.ListProcessRuns(context.Background(), workflow.RunQuery{Root: 77, Count: 1}); err == nil {
		t.Fatal("a failing graph listed as empty")
	}
}

func TestListProcessRunsAsksForNodesWithoutAStatusWhenTheStatusIsUnknown(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(e exchange) (int, string) { return http.StatusOK, `{"result":[]}` })
	if _, err := client.ListProcessRuns(context.Background(), workflow.RunQuery{Root: 77, Status: workflow.StatusUnknown, Count: 1}); err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery(seen()[0].query)
	if q.Get("nostatus") != "true" || q.Has("status") {
		t.Fatalf("query %v", q)
	}
}

func TestListProcessRunsAsksForRunNodesOnlyWhenNarrowedByAProcessSoOtherNodesLinkedToItAreNeverListed(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(exchange) (int, string) { return http.StatusOK, `{"result":[]}` })
	if _, err := client.ListProcessRuns(context.Background(), workflow.RunQuery{Root: 77, Process: 5, Count: 2}); err != nil {
		t.Fatal(err)
	}
	got := seen()
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	query, _ := url.ParseQuery(got[0].query)
	if query.Get("type") != "process-run" || query.Get("linkedto") != "5" {
		t.Fatalf("query %v", query)
	}
}
