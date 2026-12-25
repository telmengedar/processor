package ollama

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

const serverMarker = "SERVER-TEXT-MARKER-5c1d"

func completeAgainst(t *testing.T, handler http.HandlerFunc) error {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()).WithSilenceBound(200 * time.Millisecond)
	_, err := client.Complete(context.Background(), completion.Request{})
	if err == nil {
		t.Fatal("Complete returned no error although the call was made to fail")
	}
	return err
}

func answering(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestUnreadableToolCallIsRecognised(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"wrong closing tag": "XML syntax error on line 3: element <function> closed by </parameter> " + serverMarker,
		"unexpected tag":    "expected element type <function> but have <parameter> " + serverMarker,
	} {
		for route, handler := range map[string]http.HandlerFunc{
			"status 500":                     answering(http.StatusInternalServerError, `{"error":"`+text+`"}`),
			"stream entry after some output": answering(http.StatusOK, `{"message":{"content":"partial"}}`+"\n"+`{"error":"`+text+`"}`+"\n"),
		} {
			t.Run(name+" "+route, func(t *testing.T) {
				t.Parallel()
				err := completeAgainst(t, handler)
				if !errors.Is(err, completion.ErrModelReplyUnreadable) {
					t.Fatalf("error = %v, want an unreadable reply", err)
				}
				if strings.Contains(err.Error(), serverMarker) {
					t.Fatalf("the error carries the server's text: %v", err)
				}
			})
		}
	}
}

func TestOtherServerErrorsAreNotUnreadableReplies(t *testing.T) {
	t.Parallel()
	const matching = "expected element type <function> but have <parameter>"
	cases := map[string]http.HandlerFunc{
		"503 with a matching text":           answering(http.StatusServiceUnavailable, `{"error":"`+matching+`"}`),
		"400 with a matching text":           answering(http.StatusBadRequest, `{"error":"`+matching+`"}`),
		"500 without JSON":                   answering(http.StatusInternalServerError, matching),
		"500 with an empty body":             answering(http.StatusInternalServerError, ""),
		"bare EOF in the stream":             answering(http.StatusOK, `{"error":"EOF"}`),
		"incomplete stream":                  answering(http.StatusOK, `{"message":{"content":"partial"}}`),
		"undecodable stream":                 answering(http.StatusOK, matching),
		"crash text quoting a beginning":     answering(http.StatusInternalServerError, `{"error":"model runner has unexpectedly stopped: `+matching+`"}`),
		"crash stream quoting one beginning": answering(http.StatusOK, `{"error":"an error was encountered while running the model: XML syntax error on line 1"}`),
		"runner stopped":                     answering(http.StatusInternalServerError, `{"error":"model runner has unexpectedly stopped"}`),
		"runner error in the stream":         answering(http.StatusOK, `{"error":"an error was encountered while running the model"}`),
		"broken connection": func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.(*net.TCPConn).SetLinger(0)
				_ = conn.Close()
			}
		},
		"silence": func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		},
	}
	for name, handler := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := completeAgainst(t, handler)
			if errors.Is(err, completion.ErrModelReplyUnreadable) {
				t.Fatalf("an outage was read as an unreadable reply: %v", err)
			}
		})
	}
}
