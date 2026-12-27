package workflowapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func TestTheSetupProofDoesNotReachTheRunEntry(t *testing.T) {
	t.Parallel()

	always := func(*http.Request) bool { return true }
	full := WithTrustedAuth(New("fixture", &workflow.Reader{}, nil, nil, &process.Engine{}), always)
	entry := WithTrustedAuth(NewRunEntry("fixture", nil, nil), always)
	answer := func(h http.Handler, path string) int {
		response := httptest.NewRecorder()
		h.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response.Code
	}
	if got := answer(full, "/workflow/catalogue"); got != http.StatusOK {
		t.Fatalf("scenario broken: the proof does not open the full API, it answered %d", got)
	}
	for _, path := range []string{"/workflow/runs", "/workflow/catalogue"} {
		if got := answer(entry, path); got != http.StatusUnauthorized {
			t.Errorf("%s on the run entry answered %d without the token, want 401", path, got)
		}
	}
}
