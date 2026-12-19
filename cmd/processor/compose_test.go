package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/server"
)

func composedProbe(t *testing.T) (http.Handler, *[]string) {
	t.Helper()
	var legacyHits []string
	legacy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyHits = append(legacyHits, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	return composeMux(api, legacy), &legacyHits
}

func TestNoWorkflowPathReachesTheLegacyHandler(t *testing.T) {
	handler, legacyHits := composedProbe(t)

	for _, c := range []struct {
		path     string
		status   int
		location string
	}{
		{"/workflow/x", http.StatusTeapot, ""},
		{"/workflow/", http.StatusTeapot, ""},
		{"/workflow", http.StatusTemporaryRedirect, "/workflow/"},
		{"//workflow/x", http.StatusTemporaryRedirect, "/workflow/x"},
		{"/x/../workflow/y", http.StatusTemporaryRedirect, "/workflow/y"},
		{"/./workflow/y", http.StatusTemporaryRedirect, "/workflow/y"},
		{"/workflow/./y", http.StatusTemporaryRedirect, "/workflow/y"},
		{"/workflow/%2e/y", http.StatusTeapot, ""},
		{"/workflow/%2e%2e/runs", http.StatusTeapot, ""},
		{"/workflow/%2E%2E/%2e%2e/runs", http.StatusTeapot, ""},
		{"/workflow//y", http.StatusTemporaryRedirect, "/workflow/y"},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, c.path, nil))
		if response.Code != c.status {
			t.Errorf("%s answered %d, want %d", c.path, response.Code, c.status)
		}
		if got := response.Header().Get("Location"); got != c.location {
			t.Errorf("%s redirects to %q, want %q", c.path, got, c.location)
		}
	}
	if len(*legacyHits) != 0 {
		t.Fatalf("the legacy handler was reached with %v", *legacyHits)
	}
}

func TestOnlyCaseDifferingAndLegacyPathsReachTheLegacyHandler(t *testing.T) {
	handler, legacyHits := composedProbe(t)

	paths := []string{"/Workflow/x", "/health", "/process-runs", "/workflows/x"}
	for _, path := range paths {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("%s answered %d, want the legacy answer", path, response.Code)
		}
	}
	if strings.Join(*legacyHits, " ") != strings.Join(paths, " ") {
		t.Fatalf("the legacy handler saw %v, want %v", *legacyHits, paths)
	}
}

func TestAPathOutsideThePrefixInTheRoutingViewGetsTheLegacyNotFoundAnswer(t *testing.T) {
	handler := composeMux(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }), server.NewHandlerWithRuns(context.Background(), &loop.Turn{}, nil))

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		baseline := httptest.NewRecorder()
		handler.ServeHTTP(baseline, httptest.NewRequest(method, "/nothing-here", nil))
		if baseline.Code != http.StatusNotFound || baseline.Body.Len() == 0 {
			t.Fatalf("scenario broken: %s on an unknown path answered %d %q", method, baseline.Code, baseline.Body.String())
		}
		for _, route := range []string{"catalogue", "processes", "processes/101", "runs", "validate"} {
			for _, shape := range []string{
				"/x/%2e%2e/workflow/ROUTE", "/x/%2E%2E/workflow/ROUTE", "/%2e%2e/workflow/ROUTE", "/health/%2e%2e/workflow/ROUTE",
				"/workflow%2fROUTE", "/workflow%2FROUTE", "/%2fworkflow/ROUTE", "/x%2f..%2fworkflow/ROUTE",
			} {
				path := strings.Replace(shape, "ROUTE", route, 1)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(method, path, nil))
				if response.Code != baseline.Code || response.Body.String() != baseline.Body.String() || response.Header().Get("Content-Type") != baseline.Header().Get("Content-Type") {
					t.Errorf("%s %s answered %d %q, want the legacy answer %d %q", method, path, response.Code, response.Body.String(), baseline.Code, baseline.Body.String())
				}
			}
		}
	}
}

func TestNoMethodOfAWorkflowPathReachesTheLegacyHandler(t *testing.T) {
	handler, legacyHits := composedProbe(t)

	served := 0
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions} {
		for _, path := range []string{"/workflow/", "/workflow/x", "/workflow/runs", "/workflow/validate", "/workflow/processes/1"} {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(method, path, nil))
			if response.Code == http.StatusTeapot {
				served++
			}
		}
	}
	if want := 7 * 5; served != want {
		t.Fatalf("the workflow handler answered %d of %d requests", served, want)
	}
	if len(*legacyHits) != 0 {
		t.Fatalf("the legacy handler was reached with %v", *legacyHits)
	}
}

func TestUIPathsReachNeitherTheWorkflowAPINorTheLegacyHandler(t *testing.T) {
	handler, legacyHits := composedProbe(t)

	for _, c := range []struct {
		path     string
		status   int
		location string
	}{
		{"/ui/", http.StatusOK, ""},
		{"/ui/index.html", http.StatusOK, ""},
		{"/ui/missing.js", http.StatusNotFound, ""},
		{"/ui/workflow/runs", http.StatusNotFound, ""},
		{"/ui", http.StatusTemporaryRedirect, "/ui/"},
		{"/ui/../workflow/x", http.StatusTemporaryRedirect, "/workflow/x"},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, c.path, nil))
		if response.Code != c.status || response.Header().Get("Location") != c.location {
			t.Errorf("%s answered %d to %q, want %d to %q", c.path, response.Code, response.Header().Get("Location"), c.status, c.location)
		}
	}
	if len(*legacyHits) != 0 {
		t.Fatalf("the legacy handler was reached with %v", *legacyHits)
	}
}

func TestTheUIMountServesTheSecurityHeadersAndLeavesOtherPathsToTheLegacyHandler(t *testing.T) {
	handler, legacyHits := composedProbe(t)

	served := httptest.NewRecorder()
	handler.ServeHTTP(served, httptest.NewRequest(http.MethodGet, "/ui/", nil))
	if served.Code != http.StatusOK || served.Header().Get("Content-Security-Policy") == "" || served.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("/ui/ answered %d with policy %q and nosniff %q", served.Code, served.Header().Get("Content-Security-Policy"), served.Header().Get("X-Content-Type-Options"))
	}
	for _, path := range []string{"/uix", "/UI/", "/health"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Header().Get("Content-Security-Policy") != "" {
			t.Errorf("%s carries the UI policy", path)
		}
	}
	if want := "/uix /UI/ /health"; strings.Join(*legacyHits, " ") != want {
		t.Fatalf("the legacy handler saw %v, want %q", *legacyHits, want)
	}
}
