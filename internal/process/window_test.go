package process_test

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestRun_ModelRefusesThePromptAsTooLong_NamesTheWindow(t *testing.T) {
	t.Parallel()
	const marker = "SERVER-TEXT-MARKER-91fd"
	server := newChatServer(t, wireReply(http.StatusBadRequest, `{"error":"the prompt is longer than the context length currently available to the model; `+marker+`"}`))
	status, body, r := serve(t, server.client)
	if len(server.sent()) != 1 {
		t.Fatalf("requests = %d, response=%+v", len(server.sent()), r)
	}
	want := process.Error{Code: "model_context_exceeded", Message: "the prompt is longer than the model's context window"}
	if status != http.StatusUnprocessableEntity || r.Error == nil || *r.Error != want {
		t.Fatalf("status=%d error=%+v", status, r.Error)
	}
	if last := r.Trace[len(r.Trace)-1]; last.Error == nil || *last.Error != want {
		t.Fatalf("trace error = %+v", last.Error)
	}
	if bytes.Contains(body, []byte(marker)) {
		t.Fatalf("upstream text in the response: %s", body)
	}
}
