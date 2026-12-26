package divoid

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/workflow"
)

func TestListExpiredProcessRuns_SeveralPages_ReadsThemAllBeforeTheCutoffWithoutContentOrStatus(t *testing.T) {
	t.Parallel()
	client, seen := recordingServer(t, func(e exchange) (int, string) {
		if q, _ := url.ParseQuery(e.query); q.Get("continue") == "" {
			return http.StatusOK, `{"result":[{"id":8,"type":"process-run","name":"run-a","rootNodeId":77,"created":"2026-12-25T18:08:21.7336660"}],"continue":500}`
		}
		return http.StatusOK, `{"result":[{"id":9,"type":"process-run","name":"run-b","rootNodeId":77,"created":"2026-12-25T20:08:21+02:00"},{"id":10,"created":"yesterday"}]}`
	})

	nodes, err := client.ListExpiredProcessRuns(context.Background(), 77, time.Date(2026, 12, 26, 14, 0, 0, 500, time.FixedZone("CET", 7200)))

	if err != nil || len(nodes) != 3 || len(seen()) != 2 {
		t.Fatalf("%v %+v %+v", err, nodes, seen())
	}
	q, _ := url.ParseQuery(seen()[0].query)
	want := url.Values{"type": {"process-run"}, "rootNodeId": {"77"}, "createdTo": {"2026-12-26T12:00:00Z"}, "fields": {"id,type,name,rootNodeId,created"}, "sort": {"id"}, "count": {"500"}}
	if q.Encode() != want.Encode() {
		t.Fatalf("query %s, want %s", q.Encode(), want.Encode())
	}
	first := workflow.RunNode{ID: 8, Type: "process-run", Name: "run-a", Root: 77, Created: time.Date(2026, 12, 25, 18, 8, 21, 733666000, time.UTC)}
	if nodes[0] != first {
		t.Fatalf("%+v, want %+v", nodes[0], first)
	}
	if !nodes[1].Created.Equal(time.Date(2026, 12, 25, 18, 8, 21, 0, time.UTC)) || !nodes[2].Created.IsZero() {
		t.Fatalf("%+v", nodes)
	}
}

func TestListExpiredProcessRuns_UnusableListing_ReturnsAnErrorAndNoRows(t *testing.T) {
	t.Parallel()
	for name, second := range map[string]struct {
		status int
		body   string
	}{
		"a later page fails":      {http.StatusInternalServerError, `down`},
		"the cursor stands still": {http.StatusOK, `{"result":[{"id":9}],"continue":500}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client, seen := recordingServer(t, func(e exchange) (int, string) {
				if q, _ := url.ParseQuery(e.query); q.Get("continue") == "" {
					return http.StatusOK, `{"result":[{"id":8}],"continue":500}`
				}
				return second.status, second.body
			})
			nodes, err := client.ListExpiredProcessRuns(context.Background(), 77, time.Now())
			if err == nil || nodes != nil || len(seen()) != 2 {
				t.Fatalf("%v %+v %+v", err, nodes, seen())
			}
		})
	}
}

func TestDeleteProcessRun_GraphAnswer_FailsOnlyWhileTheNodeMayStillExist(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		deleted, read int
		listing       string
		failed        bool
		requests      []string
	}{
		"deleted":           {http.StatusOK, 0, ``, false, []string{"DELETE"}},
		"not found":         {http.StatusNotFound, http.StatusOK, `{"result":[]}`, false, []string{"DELETE", "GET"}},
		"still there":       {http.StatusInternalServerError, http.StatusOK, `{"result":[{"id":55}]}`, true, []string{"DELETE", "GET"}},
		"cannot be checked": {http.StatusNotFound, http.StatusInternalServerError, `down`, true, []string{"DELETE", "GET"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client, seen := recordingServer(t, func(e exchange) (int, string) {
				if e.method == http.MethodDelete {
					return c.deleted, ``
				}
				return c.read, c.listing
			})
			err := client.DeleteProcessRun(context.Background(), 55)
			var methods []string
			for _, e := range seen() {
				methods = append(methods, e.method)
			}
			if (err != nil) != c.failed || !slices.Equal(methods, c.requests) || seen()[0].path != "/api/nodes/55" {
				t.Fatalf("error %v, requests %+v", err, seen())
			}
		})
	}
}
