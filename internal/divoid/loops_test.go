package divoid

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/telmengedar/processor/internal/workflow"
)

func TestCreateRootedNodeFilesTheNodeUnderTheRootWithoutEmbedding(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(exchange) (int, string) { return http.StatusOK, `{"id":61}` })
	id, err := client.CreateRootedNode(context.Background(), 77, "process-loop", "Chat")
	got := seen()
	if err != nil || id != 61 || len(got) != 1 || got[0].method != "POST" || got[0].path != "/api/nodes" || got[0].body != `{"type":"process-loop","name":"Chat","rootNodeId":77,"skipEmbedding":true}` {
		t.Fatalf("%d %v %+v", id, err, got)
	}
}

func TestRenameNodePatchesTheNameAndDiscardNodeDeletesTheNode(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(exchange) (int, string) { return http.StatusOK, `` })
	if err := client.RenameNode(context.Background(), 61, "Renamed"); err != nil {
		t.Fatal(err)
	}
	if err := client.DiscardNode(context.Background(), 61); err != nil {
		t.Fatal(err)
	}
	got := seen()
	if len(got) != 2 || got[0].method != "PATCH" || got[0].path != "/api/nodes/61" || got[0].body != `[{"op":"replace","path":"/name","value":"Renamed"}]` {
		t.Fatalf("rename %+v", got)
	}
	if got[1].method != "DELETE" || got[1].path != "/api/nodes/61" {
		t.Fatalf("discard %+v", got[1])
	}
}

func TestRenameNodeAndDiscardNodeReportARefusal(t *testing.T) {
	t.Parallel()
	client, _ := recordingServer(t, func(exchange) (int, string) { return http.StatusBadGateway, `down` })
	if client.RenameNode(context.Background(), 61, "x") == nil || client.DiscardNode(context.Background(), 61) == nil {
		t.Fatal("a refused write was reported as done")
	}
}

func TestListLoopsAsksForLoopNodesUnderTheRootNewestFirstAndKeepsOnlyTheExactName(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(exchange) (int, string) {
		return http.StatusOK, `{"result":[{"id":9,"name":"Chat","content":"{}"},{"id":8,"name":"Chat%","content":"x"}],"continue":7}`
	})
	page, err := client.ListLoops(context.Background(), workflow.LoopQuery{Root: 77, Name: "Chat", Count: 5, Continue: 12})
	got := seen()
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	query, _ := url.ParseQuery(got[0].query)
	if got[0].path != "/api/nodes" || query.Get("type") != "process-loop" || query.Get("rootNodeId") != "77" || query.Get("name") != "Chat" || query.Get("count") != "5" || query.Get("continue") != "12" || query.Get("descending") != "true" || query.Get("fields") != "id,name,content" {
		t.Fatalf("query %v", query)
	}
	if len(page.Rows) != 1 || page.Rows[0] != (workflow.LoopRow{ID: 9, Name: "Chat", Content: "{}"}) || page.Continue == nil || *page.Continue != 7 {
		t.Fatalf("%+v", page)
	}
}

func TestListLoopsWithoutANameListsEveryRowAndReportsAnOutage(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(exchange) (int, string) {
		return http.StatusOK, `{"result":[{"id":9,"name":"A","content":"1"},{"id":8,"name":"B","content":"2"}]}`
	})
	page, err := client.ListLoops(context.Background(), workflow.LoopQuery{Root: 77, Count: 5})
	query, _ := url.ParseQuery(seen()[0].query)
	if err != nil || len(page.Rows) != 2 || page.Continue != nil || query.Has("name") || query.Has("continue") {
		t.Fatalf("%+v %v %v", page, err, query)
	}
	down, _ := recordingServer(t, func(exchange) (int, string) { return http.StatusBadGateway, `down` })
	if _, err := down.ListLoops(context.Background(), workflow.LoopQuery{Root: 77, Count: 5}); err == nil {
		t.Fatal("an outage was reported as an empty page")
	}
}
