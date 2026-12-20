package openaicompat

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/silence"
)

func profiledClient(t *testing.T, url string, client *http.Client) *Client {
	t.Helper()
	c, err := NewClient(url, "model-x", "", loop.Sampling{}, client).
		WithSilenceBound(testBound).
		WithProfile(profileForTest(t, `{"version":1,"auth":"none"}`))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func requireSilence(t *testing.T, err error, url string) {
	t.Helper()
	var silent *silence.Error
	if !errors.As(err, &silent) || silent.Bound != testBound {
		t.Fatalf("err = %v, want a silence error carrying the %v bound", err, testBound)
	}
	if want := (&silence.Error{Bound: testBound}).Error(); err.Error() != want {
		t.Fatalf("err text = %q, want exactly the silence sentence %q", err.Error(), want)
	}
	if strings.Contains(err.Error(), url) || strings.Contains(err.Error(), strings.TrimPrefix(url, "http://")) {
		t.Fatalf("err text %q carries the endpoint address", err.Error())
	}
}

func TestEveryProfiledCallKindFailsNamingSilenceWhereTheEndpointSendsNoHeadersWithinTheBound(t *testing.T) {
	t.Parallel()

	for _, kind := range callKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { holdUntilGone(r) }))
			t.Cleanup(srv.Close)

			started := time.Now()
			_, err := kind.run(profiledClient(t, srv.URL, srv.Client()))

			if elapsed := time.Since(started); elapsed < testBound || elapsed > time.Second {
				t.Fatalf("the call failed after %v, want about the %v bound", elapsed, testBound)
			}
			requireSilence(t, err, srv.URL)
		})
	}
}

func TestEveryProfiledCallKindFailsNamingSilenceWhereTheEndpointStallsInTheBodyAfterItsHeaders(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusOK, http.StatusInternalServerError} {
		for _, kind := range callKinds {
			t.Run(http.StatusText(status)+"/"+kind.name, func(t *testing.T) {
				t.Parallel()
				headersSent := make(chan struct{}, 8)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					w.WriteHeader(status)
					_, _ = io.WriteString(w, `{"choices":`)
					w.(http.Flusher).Flush()
					headersSent <- struct{}{}
					holdUntilGone(r)
				}))
				t.Cleanup(srv.Close)

				_, err := kind.run(profiledClient(t, srv.URL, srv.Client()))

				if len(headersSent) == 0 {
					t.Fatal("the endpoint never sent its headers, so no stall in the body was observed")
				}
				requireSilence(t, err, srv.URL)
			})
		}
	}
}

func TestAProfiledCallThatFailsOtherwiseThanBySilenceStillReturnsTheFixedOpaqueError(t *testing.T) {
	t.Parallel()

	const url = "http://203.0.113.7:9"
	for _, kind := range callKinds {
		attempts := 0
		refusing := &http.Client{Transport: profileTransport(func(*http.Request) (*http.Response, error) {
			attempts++
			return nil, errors.New("dial tcp 203.0.113.7:9: connect: connection refused")
		})}

		started := time.Now()
		_, err := kind.run(profiledClient(t, url, refusing))

		if attempts != 1 {
			t.Fatalf("%s: the transport was reached %d times, so no refused connection was observed", kind.name, attempts)
		}
		if elapsed := time.Since(started); elapsed >= testBound {
			t.Fatalf("%s: the refusal took %v, so the silence bound may have fired and this proves nothing", kind.name, elapsed)
		}
		if err != errProfileUnavailable {
			t.Fatalf("%s: err = %v, want the fixed opaque error", kind.name, err)
		}
		if strings.Contains(err.Error(), "203.0.113.7") || strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "dial") {
			t.Fatalf("%s: err text %q carries transport words or the address", kind.name, err.Error())
		}
	}
}

func TestAProfiledReplyThatArrivesWholeWithinTheBoundCompletesAndOneThatArrivesLaterFailsNamingSilence(t *testing.T) {
	t.Parallel()

	reply := func(after time.Duration) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-time.After(after):
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, stopResponse)
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	for _, kind := range callKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			prompt, late := reply(testBound/4), reply(3*testBound)

			got, err := kind.run(profiledClient(t, prompt.URL, prompt.Client()))
			if err != nil || textOf(got) != "the answer" {
				t.Fatalf("a reply within the bound: text = %q, err = %v", textOf(got), err)
			}

			_, err = kind.run(profiledClient(t, late.URL, late.Client()))
			requireSilence(t, err, late.URL)
		})
	}
}
