package process_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/openaiprofile"
	"github.com/telmengedar/processor/internal/process"
)

func TestARunAnswersModelUnavailableNamingTheSilenceWhereTheEndpointStaysSilentPastTheBound(t *testing.T) {
	g, p := authored(t, modelBlueprint())
	var chats atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chats.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	model := ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client()).WithSilenceBound(100 * time.Millisecond)

	result := (&process.Engine{Graph: g, Model: model}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})

	if chats.Load() == 0 {
		t.Fatal("the endpoint was never asked, so no silence was observed")
	}
	if result.Error == nil || result.Error.Code != "model_unavailable" {
		t.Fatalf("error = %+v, want model_unavailable", result.Error)
	}
	if want := "the endpoint was silent: nothing was received for 100ms, the longest silence allowed"; result.Error.Message != want {
		t.Fatalf("message = %q, want %q", result.Error.Message, want)
	}
}

func TestARunAnswersModelUnavailableNamingTheSilenceWhereAProfiledEndpointStaysSilentPastTheBound(t *testing.T) {
	g, p := authored(t, modelBlueprint())
	var chats atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chats.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	profile, err := openaiprofile.Parse(`{"version":1,"auth":"none"}`)
	if err != nil {
		t.Fatal(err)
	}
	model, err := openaicompat.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client()).WithSilenceBound(100 * time.Millisecond).WithProfile(profile)
	if err != nil {
		t.Fatal(err)
	}

	result := (&process.Engine{Graph: g, Model: model}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})

	if chats.Load() == 0 {
		t.Fatal("the endpoint was never asked, so no silence was observed")
	}
	if result.Error == nil || result.Error.Code != "model_unavailable" {
		t.Fatalf("error = %+v, want model_unavailable", result.Error)
	}
	if want := "the endpoint was silent: nothing was received for 100ms, the longest silence allowed"; result.Error.Message != want {
		t.Fatalf("message = %q, want %q", result.Error.Message, want)
	}
}
