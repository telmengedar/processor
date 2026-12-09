package runhttp

import (
	"net/http"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/process"
)

func TestEveryRunErrorCodeMapsToItsStatus(t *testing.T) {
	t.Parallel()

	cases := map[string]int{
		"invalid_model":      http.StatusBadRequest,
		"invalid_request":    http.StatusBadRequest,
		"invalid_arguments":  http.StatusBadRequest,
		"invalid_definition": http.StatusBadRequest,
		"definition_changed": http.StatusBadRequest,
		"process_not_unique": http.StatusBadRequest,
		"graph_unavailable":  http.StatusBadGateway,
		"model_unavailable":  http.StatusBadGateway,
		"process_cancelled":  http.StatusGatewayTimeout,
		"visit_limit":        http.StatusUnprocessableEntity,
		"":                   http.StatusUnprocessableEntity,
	}
	for code, want := range cases {
		if got := Status(process.Response{Error: &process.Error{Code: code}}); got != want {
			t.Errorf("%q answers %d, want %d", code, got, want)
		}
	}
	if got := Status(process.Response{Status: "completed"}); got != http.StatusOK {
		t.Errorf("a run without an error answers %d", got)
	}
}

func TestAnEngineWithoutARunBoundIsGivenTenMinutes(t *testing.T) {
	t.Parallel()

	if got := boundOf(&process.Engine{}); got != 10*time.Minute {
		t.Fatalf("the run bound of an engine with no override = %v, want 10m", got)
	}
}

func TestAnEngineRunBoundReplacesTheDefault(t *testing.T) {
	t.Parallel()

	if got := boundOf(&process.Engine{RunBound: time.Hour}); got != time.Hour {
		t.Fatalf("the run bound of an engine configured for 1h = %v", got)
	}
}
