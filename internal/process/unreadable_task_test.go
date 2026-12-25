//go:build integration

package process

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
)

func unreadableEndpoint(o *Operator, client completion.Model, failures int) *int {
	inner, unread := o.Engine.Model, new(int)
	o.Engine.Model = completionModel(func(ctx context.Context, r completion.Request) (completion.Result, error) {
		if *unread < failures {
			*unread++
			return client.Complete(ctx, r)
		}
		return inner.Complete(ctx, r)
	})
	return unread
}

func TestOperatorTaskSurvivesOneUnreadableReply(t *testing.T) {
	t.Parallel()
	const marker = "SERVER-TEXT-MARKER-91aa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			_, _ = w.Write([]byte(`{"thinking":{"values":["medium"],"default":"medium"}}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"expected element type <function> but have <parameter> ` + marker + `"}`))
	}))
	t.Cleanup(srv.Close)
	client := ollama.NewClient(srv.URL, "fixture", "", loop.Sampling{}, srv.Client())

	t.Run("one unreadable reply", func(t *testing.T) {
		cleanOperator, _, _ := groundingFixture(t, nil)
		clean := groundedTask(t, cleanOperator)
		o, _, calls := groundingFixture(t, nil)
		unread := unreadableEndpoint(o, client, 1)
		event := groundedTask(t, o)
		if *unread != 1 || clean.Outcome != "answered" || event.Outcome != "answered" || event.Answer != groundedDraft {
			t.Fatalf("unread=%d clean=%+v event=%+v", *unread, clean.TaskResponse, event.TaskResponse)
		}
		if event.Usage.ModelCalls != clean.Usage.ModelCalls+1 || event.Usage.ModelCalls != *calls+1 {
			t.Fatalf("calls=%d clean=%+v event=%+v", *calls, clean.Usage, event.Usage)
		}
	})
	t.Run("two unreadable replies", func(t *testing.T) {
		o, store, _ := groundingFixture(t, nil)
		unread := unreadableEndpoint(o, client, 2)
		event := groundedTask(t, o)
		if *unread != 2 || event.Outcome != "failed" || event.Error == nil || event.Error.Code != "invalid_decision" || event.Usage.ModelCalls != 2 {
			t.Fatalf("unread=%d event=%+v error=%+v", *unread, event.TaskResponse, event.Error)
		}
		response, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		receipts := storedContents(store, "task-run")
		if len(receipts) != 1 || !strings.Contains(receipts[0], "invalid_decision") {
			t.Fatalf("receipts=%v", receipts)
		}
		for _, text := range append(receipts, string(response)) {
			if strings.Contains(text, marker) {
				t.Fatalf("server text reached a response or receipt: %s", text)
			}
		}
	})
}
