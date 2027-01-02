package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/openaiprofile"
	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/runhttp"
)

const answeredMarker = "SERVER-TEXT-MARKER-41c9"

func statusAdapters(t *testing.T) map[string]func(*httptest.Server) completion.Model {
	t.Helper()
	profile, err := openaiprofile.Parse(`{"version":1,"auth":"none"}`)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]func(*httptest.Server) completion.Model{
		"ollama": func(s *httptest.Server) completion.Model {
			return ollama.NewClient(s.URL, "configured", "", loop.Sampling{}, s.Client())
		},
		"openai": func(s *httptest.Server) completion.Model {
			return openaicompat.NewClient(s.URL, "configured", "", loop.Sampling{}, s.Client())
		},
		"openai profiled": func(s *httptest.Server) completion.Model {
			client, err := openaicompat.NewClient(s.URL, "configured", "", loop.Sampling{}, s.Client()).WithProfile(profile)
			if err != nil {
				t.Fatal(err)
			}
			return client
		},
	}
}

func refusingServer(t *testing.T, status int, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"%s"}}`, answeredMarker)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRun_ModelAnswersNonSuccessStatus_NamesTheStatus(t *testing.T) {
	t.Parallel()
	for name, adapter := range statusAdapters(t) {
		for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("%s/%d", name, status), func(t *testing.T) {
				t.Parallel()
				g, p := authored(t, modelBlueprint())
				var calls atomic.Int32
				model := adapter(refusingServer(t, status, &calls))

				result := (&process.Engine{Graph: g, Model: model}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})

				if calls.Load() != 1 {
					t.Fatalf("calls = %d, want one", calls.Load())
				}
				want := fmt.Sprintf("step completion failed: model server answered status %d", status)
				if result.Error == nil || result.Error.Code != "model_unavailable" || result.Error.Message != want {
					t.Fatalf("error = %+v, want model_unavailable %q", result.Error, want)
				}
				if got := runhttp.Status(result); got != http.StatusBadGateway {
					t.Errorf("status = %d", got)
				}
				if last := result.Trace[len(result.Trace)-1]; last.Error == nil || last.Error.Message != want {
					t.Errorf("trace error = %+v", last.Error)
				}
				raw, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), answeredMarker) || strings.Contains(string(raw), "127.0.0.1") {
					t.Errorf("server text or address in %s", raw)
				}
			})
		}
	}
}

func TestRun_ModelTransportFails_ClaimsNoStatus(t *testing.T) {
	t.Parallel()
	for name, adapter := range statusAdapters(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, p := authored(t, modelBlueprint())
			var calls atomic.Int32
			srv := refusingServer(t, http.StatusOK, &calls)
			model := adapter(srv)
			srv.Close()

			result := (&process.Engine{Graph: g, Model: model}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"message": "message"}})

			if result.Error == nil || result.Error.Code != "model_unavailable" || result.Error.Message != "step completion failed" {
				t.Fatalf("error = %+v", result.Error)
			}
		})
	}
}

func TestRun_ModelSelectionAnswersNonSuccessStatus_NamesTheStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status        int
		code, message string
	}{
		{http.StatusForbidden, "model_unavailable", "model selection preflight failed: model server answered status 403"},
		{http.StatusNotFound, "invalid_model", "selected model is unavailable or unsupported: model server answered status 404"},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			t.Parallel()
			g, p := authored(t, modelBlueprint())
			var calls atomic.Int32
			srv := refusingServer(t, tc.status, &calls)
			model := ollama.NewClient(srv.URL, "configured", "", loop.Sampling{}, srv.Client())
			override := "other"

			result := (&process.Engine{Graph: g, Model: model}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Model: &override, Arguments: map[string]any{"message": "message"}})

			if calls.Load() != 1 {
				t.Fatalf("calls = %d, want the preflight only", calls.Load())
			}
			if result.Error == nil || result.Error.Code != tc.code || result.Error.Message != tc.message {
				t.Fatalf("error = %+v", result.Error)
			}
		})
	}
}
