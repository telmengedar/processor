package process_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/openaiprofile"
	"github.com/telmengedar/processor/internal/server/runhttp"
)

func TestAContentFilterAndAnUnpricedModelAreCalledOnceAndRecordedApartFromAnOutage(t *testing.T) {
	const profile = `{"version":1,"sampling":"none","refusals":[{"status":503,"code":"model_unpriced","class":"budget_refused"}]}`
	for _, tc := range []struct {
		name, body, code string
		status, run      int
	}{
		{"content filter", `{"choices":[{"finish_reason":"content_filter","message":{"role":"assistant"}}]}`, "model_refused", 200, http.StatusUnprocessableEntity},
		{"model unpriced", `{"error":{"code":"model_unpriced"}}`, "model_budget_refused", 503, http.StatusTooManyRequests},
		{"outage", `{"error":{"code":"upstream_error"}}`, "model_unavailable", 503, http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			parsed, err := openaiprofile.Parse(profile)
			if err != nil {
				t.Fatal(err)
			}
			client, err := openaicompat.NewClient(srv.URL, "model", "", loop.Sampling{}, srv.Client()).WithProfile(parsed)
			if err != nil {
				t.Fatal(err)
			}
			blueprint := retryBlueprint(map[string]any{"attempts": 3, "temperature": 0.3})
			delete(draftBody(&blueprint, "s0"), "thinking")

			response := runRetry(t, blueprint, client)

			if calls != 1 || response.Error == nil {
				t.Fatalf("calls=%d response=%+v", calls, response)
			}
			if response.Error.Code != tc.code || runhttp.Status(response) != tc.run {
				t.Errorf("error = %+v status = %d, want %s %d", response.Error, runhttp.Status(response), tc.code, tc.run)
			}
			if len(response.Trace) != 1 || response.Trace[0].Temperature != nil {
				t.Errorf("trace = %+v", response.Trace)
			}
		})
	}
}
