package openaicompat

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

func windowClients(t *testing.T, status int, body string) map[string]*Client {
	t.Helper()
	srv, _ := respondingServer(t, status, body)
	profiled, err := NewClient("https://configured.invalid", "model-x", "", loop.Sampling{}, &http.Client{Transport: profileTransport(func(*http.Request) (*http.Response, error) {
		return profileResponse(status, body), nil
	})}).WithProfile(profileForTest(t, `{"version":1}`))
	if err != nil {
		t.Fatal(err)
	}
	return map[string]*Client{"plain": NewClient(srv.URL, "model-x", "", loop.Sampling{}, srv.Client()), "profiled": profiled}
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

func TestComplete_OpenAIStalledErrorBodyOnAnotherStatus_FailsWithoutWaitingForIt(t *testing.T) {
	t.Parallel()
	const bound = 10 * time.Second
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusInternalServerError} {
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

func TestExceedsContext_OpenAIErrorCode_NamesItWithoutTheUpstreamText(t *testing.T) {
	t.Parallel()
	const marker = "SERVER-TEXT-MARKER-4a1c"
	body := `{"error":{"code":"context_length_exceeded","message":"` + marker + `"}}`
	for kind, client := range windowClients(t, http.StatusBadRequest, body) {
		for name, call := range modelCalls(client) {
			t.Run(kind+"/"+name, func(t *testing.T) {
				err := call()
				if !errors.Is(err, completion.ErrModelContextExceeded) {
					t.Fatalf("err = %v", err)
				}
				var answered *completion.StatusError
				if errors.As(err, &answered) {
					t.Fatalf("the context class names a status: %v", err)
				}
				if strings.Contains(err.Error(), marker) {
					t.Fatalf("upstream text carried: %v", err)
				}
			})
		}
	}
}

func TestExceedsContext_OtherOpenAIRefusal_IsNotNamed(t *testing.T) {
	t.Parallel()
	for reply, tc := range map[string]struct {
		status int
		body   string
	}{
		"other code":          {http.StatusBadRequest, `{"error":{"code":"invalid_request","message":"no"}}`},
		"numeric code":        {http.StatusBadRequest, `{"error":{"code":400,"message":"context_length_exceeded"}}`},
		"the code on a 500":   {http.StatusInternalServerError, `{"error":{"code":"context_length_exceeded"}}`},
		"the code in message": {http.StatusBadRequest, `{"error":{"message":"context_length_exceeded"}}`},
	} {
		for kind, client := range windowClients(t, tc.status, tc.body) {
			for name, call := range modelCalls(client) {
				t.Run(reply+"/"+kind+"/"+name, func(t *testing.T) {
					err := call()
					if err == nil || errors.Is(err, completion.ErrModelContextExceeded) {
						t.Fatalf("err = %v", err)
					}
				})
			}
		}
	}
}
