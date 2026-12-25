package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/runhttp"
	"github.com/telmengedar/processor/internal/server/workflowapi"
	"github.com/telmengedar/processor/internal/workflow"
)

func runEntryEnv(t *testing.T, runsAddr string) {
	t.Helper()
	for key, value := range map[string]string{
		"PROCESSOR_HTTP_ADDR":      "127.0.0.1:0",
		"PROCESSOR_RUNS_ADDR":      runsAddr,
		"PROCESSOR_DIVOID_URL":     "https://graph.invalid",
		"PROCESSOR_DIVOID_KEY":     "a-key",
		"PROCESSOR_MODEL_URL":      "http://model.invalid/v1",
		"PROCESSOR_MODEL_ID":       "ai/test-requested",
		"PROCESSOR_WORKFLOW_TOKEN": "fixture-token",
		"PROCESSOR_WORKFLOW_ROOT":  "77",
	} {
		t.Setenv(key, value)
	}
}

func TestARunEntryThatCannotBindStopsTheStart(t *testing.T) {
	taken := listenLoopback(t)
	runEntryEnv(t, taken.Addr().String())

	var log strings.Builder
	code := make(chan int, 1)
	go func() { code <- run(&log) }()
	select {
	case got := <-code:
		if got != 1 {
			t.Fatalf("exit code = %d, want 1; log=%s", got, log.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the service started although its run entry could not be bound")
	}
	if !strings.Contains(log.String(), "level=ERROR msg=\"run entry listen\" addr="+taken.Addr().String()) {
		t.Fatalf("the bind failure does not name the address; log=%s", log.String())
	}
	if strings.Contains(log.String(), "msg=listening") {
		t.Fatalf("a listener served before the start was refused; log=%s", log.String())
	}
}

func TestARunEntryThatStopsServingEndsTheService(t *testing.T) {
	main, entry := listenLoopback(t), listenLoopback(t)
	entry.Close()

	done := make(chan error, 1)
	go func() {
		done <- serveAndDrain(context.Background(), endpoint{main, http.NewServeMux()}, nil, nil, quietLogger(), 0, &endpoint{entry, http.NewServeMux()})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the service ended without reporting that the run entry stopped serving")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the service kept serving without its run entry")
	}
	if conn, err := net.DialTimeout("tcp", main.Addr().String(), time.Second); err == nil {
		conn.Close()
		t.Fatal("the main listener still accepts")
	}
}

func TestARunInFlightOnTheRunEntryIsDrainedAndRecordedAtShutdown(t *testing.T) {
	store := &slowStore{}
	runs := workflow.NewRuns(store, 1, nil)
	main, entry := listenLoopback(t), listenLoopback(t)

	started, release := make(chan struct{}), make(chan struct{})
	entryHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Request: process.Request{Arguments: map[string]any{}}, Response: process.Response{Status: "completed"}})
		w.WriteHeader(http.StatusOK)
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serveAndDrain(ctx, endpoint{main, http.NewServeMux()}, nil, runs, quietLogger(), 0, &endpoint{entry, entryHandler})
	}()

	answered := make(chan int, 1)
	go func() {
		response, err := bounded.Get("http://" + entry.Addr().String() + "/")
		if err != nil {
			answered <- -1
			return
		}
		response.Body.Close()
		answered <- response.StatusCode
	}()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("the run entry's handler was never reached")
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	close(release)

	select {
	case code := <-answered:
		if code != http.StatusOK {
			t.Fatalf("the in-flight request answered %d", code)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the in-flight request never answered")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.written != 1 {
		t.Fatalf("%d of 1 in-flight run records were written when the service returned", store.written)
	}
}

func TestTheMainListenerThatStopsServingEndsTheRunEntry(t *testing.T) {
	main, entry := listenLoopback(t), listenLoopback(t)
	main.Close()

	done := make(chan error, 1)
	go func() {
		done <- serveAndDrain(context.Background(), endpoint{main, http.NewServeMux()}, nil, nil, quietLogger(), 0, &endpoint{entry, http.NewServeMux()})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the service ended without reporting that the main listener stopped serving")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the run entry kept the service alive without its main listener")
	}
}

func TestTheConfiguredGraceReachesTheDrainOfTheRunEntry(t *testing.T) {
	main, entry := listenLoopback(t), listenLoopback(t)
	started, cause := make(chan struct{}), make(chan error, 1)
	holding := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		cause <- context.Cause(r.Context())
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serveAndDrain(ctx, endpoint{main, http.NewServeMux()}, nil, nil, quietLogger(), 50*time.Millisecond, &endpoint{entry, holding})
	}()
	go func() {
		if response, err := bounded.Get("http://" + entry.Addr().String() + "/"); err == nil {
			response.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("no run was in flight on the run entry")
	}
	cancel()
	select {
	case got := <-cause:
		if !errors.Is(got, runhttp.ErrShutdown) {
			t.Errorf("the run entry cancelled its run with %v, want the shutdown cause", got)
		}
	case <-time.After(2 * time.Second):
		t.Error("the run entry never cancelled its run: the configured grace did not reach its drain")
	}
	<-done
}

func TestARequestWithoutTheTokenNeverWaitsForItsBodyOnTheRunEntry(t *testing.T) {
	main, entry := listenLoopback(t), listenLoopback(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serveAndDrain(ctx, endpoint{main, http.NewServeMux()}, nil, nil, quietLogger(), 30*time.Second, &endpoint{entry, workflowapi.NewRunEntry("fixture-token", nil, nil)})
	}()

	send := func(head string) (net.Conn, *bufio.Reader) {
		t.Helper()
		conn, err := net.DialTimeout("tcp", entry.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.WriteString(conn, head); err != nil {
			t.Fatal(err)
		}
		return conn, bufio.NewReader(conn)
	}

	for name, head := range map[string]string{
		"announced body":  "POST /workflow/runs HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n",
		"wrong token":     "POST /workflow/runs HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer wrong\r\nContent-Length: 1000\r\n\r\n",
		"large body":      "POST /workflow/runs HTTP/1.1\r\nHost: x\r\nContent-Length: 1048576\r\n\r\n",
		"chunked body":    "POST /workflow/runs HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n",
		"expect continue": "POST /workflow/runs HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\nExpect: 100-continue\r\n\r\n",
		"unclean path":    "POST //workflow/./runs HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n",
		"unknown path":    "PUT /ui/ HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n",
		"body on a GET":   "GET /workflow/runs HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n",
		"options star":    "OPTIONS * HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n",
		"no body":         "GET /workflow/runs HTTP/1.1\r\nHost: x\r\n\r\n",
	} {
		_, reader := send(head)
		response, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Errorf("%s: no answer: %v", name, err)
			continue
		}
		if _, err := io.ReadAll(response.Body); err != nil {
			t.Errorf("%s: the answer was cut off: %v", name, err)
		}
		if response.StatusCode != http.StatusUnauthorized || !response.Close {
			t.Errorf("%s: answered %d, closing %v, want 401 on a closing connection", name, response.StatusCode, response.Close)
		}
		if _, err := reader.ReadByte(); err != io.EOF {
			t.Errorf("%s: the connection stayed open after the answer: %v", name, err)
		}
	}

	body := `{"processId":1,"arguments":{}}`
	conn, reader := send(fmt.Sprintf("POST /workflow/runs HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer fixture-token\r\nContent-Length: %d\r\n\r\n", len(body)))
	time.Sleep(200 * time.Millisecond)
	if _, err := io.WriteString(conn, body); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("a permitted request whose body came late got no answer: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable || response.Close {
		t.Fatalf("a permitted request whose body came late answered %d, closing %v", response.StatusCode, response.Close)
	}

	send("POST /workflow/runs HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n")
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("requests without the token held up the shutdown")
	}
}
