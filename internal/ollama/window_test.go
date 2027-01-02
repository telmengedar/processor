package ollama

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

const windowRefusalText = "the prompt is longer than the context length currently available to the model; shorten the prompt, adjust the context length in settings, or use a model with a longer context length"

func modelCalls(c *Client) map[string]func() error {
	return map[string]func() error{
		"complete": func() error {
			_, err := c.Complete(context.Background(), completion.Request{})
			return err
		},
		"judge": func() error {
			_, err := c.Judge(context.Background(), judgeInput())
			return err
		},
		"condense": func() error {
			_, err := c.Condense(context.Background(), "prompt", 1)
			return err
		},
		"derive": func() error {
			_, err := c.Derive(context.Background(), "prompt", 1, false)
			return err
		},
	}
}

func stallingServer(t *testing.T, status int) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_ = http.NewResponseController(w).Flush()
		<-release
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	return srv
}

func TestComplete_OllamaStalledErrorBodyOnAnotherStatus_FailsWithoutWaitingForIt(t *testing.T) {
	t.Parallel()
	const bound = 10 * time.Second
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			t.Parallel()
			srv := stallingServer(t, status)
			c := NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()).WithSilenceBound(bound)

			started := time.Now()
			_, err := c.Complete(context.Background(), completion.Request{})
			elapsed := time.Since(started)

			var answered *completion.StatusError
			if !errors.As(err, &answered) || answered.Status != status {
				t.Fatalf("err = %v", err)
			}
			if elapsed >= bound/2 {
				t.Fatalf("waited %s for a body the outcome does not depend on", elapsed)
			}
		})
	}
}

func TestExceedsContext_OllamaWindowSentence_NamesItWithoutTheUpstreamText(t *testing.T) {
	t.Parallel()
	const marker = "SERVER-TEXT-MARKER-4a1c"
	srv, _ := respondingServer(t, http.StatusBadRequest, `{"error":"`+windowRefusalText+" "+marker+`"}`)
	for name, call := range modelCalls(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client())) {
		t.Run(name, func(t *testing.T) {
			err := call()
			if !errors.Is(err, completion.ErrModelContextExceeded) {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), "shorten the prompt") {
				t.Fatalf("upstream text carried: %v", err)
			}
		})
	}
}

func TestExceedsContext_OtherOllamaRefusal_IsNotNamed(t *testing.T) {
	t.Parallel()
	for reply, tc := range map[string]struct {
		status int
		body   string
	}{
		"other 400":             {http.StatusBadRequest, `{"error":"model does not support tools"}`},
		"window text on a 500":  {http.StatusInternalServerError, `{"error":"` + windowRefusalText + `"}`},
		"400 quoting the text":  {http.StatusBadRequest, `{"error":"invalid message: ` + windowRefusalText + `"}`},
		"400 without any error": {http.StatusBadRequest, `{}`},
	} {
		srv, _ := respondingServer(t, tc.status, tc.body)
		for name, call := range modelCalls(NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client())) {
			t.Run(reply+"/"+name, func(t *testing.T) {
				err := call()
				if err == nil || errors.Is(err, completion.ErrModelContextExceeded) || !strings.Contains(err.Error(), "status ") {
					t.Fatalf("err = %v", err)
				}
			})
		}
	}
}
