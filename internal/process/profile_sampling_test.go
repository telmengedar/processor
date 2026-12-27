package process_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/openaiprofile"
)

func TestStepAndRetryTemperaturesAreNeitherSentNorTracedUnderAProfileWithoutSampling(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		bodies = append(bodies, string(raw))
		content := ""
		if len(bodies) > 1 {
			content = "answer"
		}
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"`+content+`"}}]}`)
	}))
	t.Cleanup(srv.Close)
	profile, err := openaiprofile.Parse(`{"version":1,"sampling":"none"}`)
	if err != nil {
		t.Fatal(err)
	}
	client, err := openaicompat.NewClient(srv.URL, "model", "", loop.Sampling{Temperature: new(float64), TopP: new(float64)}, srv.Client()).WithProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	blueprint := retryBlueprint(map[string]any{"attempts": 1, "temperature": 0.3})
	delete(draftBody(&blueprint, "s0"), "thinking")

	response := runRetry(t, blueprint, client)

	if response.Error != nil || response.Status != "completed" || len(bodies) != 2 || len(response.Trace) == 0 || len(response.Trace[0].Attempts) != 2 {
		t.Fatalf("scenario failed: calls=%d response=%+v", len(bodies), response)
	}
	for i, body := range bodies {
		if strings.Contains(body, `"temperature"`) || strings.Contains(body, `"top_p"`) || strings.Contains(body, `"top_k"`) {
			t.Errorf("request %d carries sampling: %s", i, body)
		}
	}
	traced, err := json.Marshal(response.Trace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(traced), `"temperature"`) {
		t.Errorf("trace names a temperature that was not sent: %s", traced)
	}
}
