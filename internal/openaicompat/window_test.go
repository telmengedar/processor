package openaicompat

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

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

func TestExceedsContext_WindowRefusal_NamesItWithoutTheUpstreamText(t *testing.T) {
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
				if strings.Contains(err.Error(), marker) {
					t.Fatalf("upstream text carried: %v", err)
				}
			})
		}
	}
}

func TestExceedsContext_OtherRefusal_IsNotNamed(t *testing.T) {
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
