package server

import (
	"github.com/telmengedar/processor/internal/process"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTaskRoutesAuthenticateBeforeReadingBody(t *testing.T) {
	for _, handler := range []func(*process.Operator) http.HandlerFunc{func(o *process.Operator) http.HandlerFunc { return handleTaskRunsWithController(o, nil) }, handleTaskFeedback} {
		for _, operator := range []*process.Operator{nil, {}} {
			request := httptest.NewRequest("POST", "/task-runs", strings.NewReader("not JSON"))
			request.Header.Set("Authorization", "Bearer untrusted")
			response := httptest.NewRecorder()
			handler(operator)(response, request)
			expected := 401
			if operator == nil {
				expected = 503
			}
			if response.Code != expected {
				t.Fatalf("auth did not precede decoding: status%d", response.Code)
			}
		}
	}
}
func TestTaskClosedJSONRejectsScopeAndAmbiguousKeys(t *testing.T) {
	for _, body := range []string{`{"task":"one","parameters":{},"principal":7}`, `{"task":"one","task":"two","parameters":{}}`, `{"task":"one","parameters":{}} {}`, string([]byte{'{', '"', 't', 'a', 's', 'k', '"', ':', '"', 255, '"', '}'})} {
		request := httptest.NewRequest("POST", "/task-runs", strings.NewReader(body))
		response := httptest.NewRecorder()
		var target process.TaskRequest
		if taskDecode(response, request, &target, 8192) || response.Code != 400 {
			t.Fatalf("ambiguous/foreign request admitted: %q", body)
		}
	}
}
