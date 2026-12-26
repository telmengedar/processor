package silence_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/telmengedar/processor/internal/silence"
)

const bound = 100 * time.Millisecond

func holdUntilGone(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	select {
	case <-r.Context().Done():
	case <-time.After(2 * time.Second):
	}
}

func request(t *testing.T, server *httptest.Server) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestDoReturnsTheSilenceErrorWhereTheEndpointSendsNothingBeforeItsFirstByte(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(holdUntilGone))
	t.Cleanup(server.Close)
	watch := silence.Begin(context.Background(), bound)
	defer watch.End()

	started := time.Now()
	_, err := watch.Do(server.Client(), request(t, server))

	var silent *silence.Error
	if !errors.As(err, &silent) || silent.Bound != bound {
		t.Fatalf("err = %v, want a silence error carrying the %v bound", err, bound)
	}
	if elapsed := time.Since(started); elapsed < bound {
		t.Fatalf("the call failed after %v, before the %v bound had passed", elapsed, bound)
	}
}

func TestReadingTheBodyReturnsTheSilenceErrorWhereTheEndpointGoesQuietMidStream(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first chunk\n")
		w.(http.Flusher).Flush()
		holdUntilGone(w, r)
	}))
	t.Cleanup(server.Close)
	watch := silence.Begin(context.Background(), bound)
	defer watch.End()

	resp, err := watch.Do(server.Client(), request(t, server))
	if err != nil {
		t.Fatalf("the first byte arrived and the call still failed: %v", err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)

	var silent *silence.Error
	if string(got) != "first chunk\n" || !errors.As(err, &silent) {
		t.Fatalf("read %q with err %v, want the first chunk and then a silence error", got, err)
	}
}

func TestReadingTheBodyCompletesWhereChunksKeepArrivingLongerThanTheBound(t *testing.T) {
	t.Parallel()

	const chunks, gap = 40, 5 * time.Millisecond
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for range chunks {
			_, _ = io.WriteString(w, "x")
			w.(http.Flusher).Flush()
			time.Sleep(gap)
		}
	}))
	t.Cleanup(server.Close)
	watch := silence.Begin(context.Background(), bound)
	defer watch.End()

	started := time.Now()
	resp, err := watch.Do(server.Client(), request(t, server))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)

	if elapsed := time.Since(started); elapsed <= bound {
		t.Fatalf("the stream lasted %v, which does not outlast the %v bound, so this proves nothing", elapsed, bound)
	}
	if err != nil || len(got) != chunks {
		t.Fatalf("read %d bytes with err %v, want all %d bytes and no error", len(got), err, chunks)
	}
}

func TestTheClockRestartsWhenTheResponseHeadersArriveSoTheFirstBodyByteMayTakeAFullBoundMore(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		const bound, wait = 200 * time.Millisecond, 150 * time.Millisecond
		server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(wait)
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			time.Sleep(wait)
			_, _ = io.WriteString(w, "body")
		}))
		watch := silence.Begin(context.Background(), bound)
		defer watch.End()

		started := time.Now()
		resp, err := watch.Do(server.Client(), request(t, server))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)

		if err != nil || string(got) != "body" {
			t.Fatalf("read %q with err %v, want the body and no error", got, err)
		}
		if elapsed := time.Since(started); elapsed <= bound {
			t.Fatalf("the reply lasted %v, which does not outlast the %v bound, so this proves nothing", elapsed, bound)
		}
	})
}

func TestFiredReturnsNilWhileTheEndpointIsWithinTheBoundAndTheSilenceErrorOnceItIsNot(t *testing.T) {
	t.Parallel()

	watch := silence.Begin(context.Background(), bound)
	defer watch.End()
	if watch.Fired() != nil {
		t.Fatal("the watch reports silence before the bound has passed")
	}

	time.Sleep(2 * bound)

	if silent := watch.Fired(); silent == nil || silent.Bound != bound {
		t.Fatalf("Fired = %v, want the silence error carrying the %v bound", silent, bound)
	}
}

func TestDoReturnsTheParentsCancellationWhereTheParentWasCancelledAndNothingWentSilent(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(holdUntilGone))
	t.Cleanup(server.Close)
	parent, cancel := context.WithCancel(context.Background())
	watch := silence.Begin(parent, time.Minute)
	defer watch.End()
	time.AfterFunc(20*time.Millisecond, cancel)

	_, err := watch.Do(server.Client(), request(t, server))

	var silent *silence.Error
	if err == nil || errors.As(err, &silent) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the parent's cancellation and no silence error", err)
	}
	if watch.Fired() != nil {
		t.Fatal("the watch reports silence for a call the parent cancelled")
	}
}
