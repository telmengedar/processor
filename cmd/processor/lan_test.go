package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server"
	"github.com/telmengedar/processor/internal/server/runhttp"
	"github.com/telmengedar/processor/internal/workflow"
)

var allMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions}

func lanProbe() (http.Handler, *[]string) {
	var workflowHits []string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workflowHits = append(workflowHits, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	return composeLANMux(api), &workflowHits
}

func settle(handler http.Handler, method, path string) int {
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(method, path, nil))
	if location := response.Header().Get("Location"); location != "" && response.Code >= 300 && response.Code < 400 {
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, location, nil))
	}
	return response.Code
}

var bounded = &http.Client{Timeout: 3 * time.Second}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func listenLoopback(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func TestNoLegacyRouteIsAnsweredByTheLANComposition(t *testing.T) {
	legacyRoutes := []string{"/health", "/runs", "/process-runs", "/task-runs", "/task-runs/7", "/task-runs/7/input", "/task-feedback", "/", "/anything-else"}

	full, legacyHits := composedProbe(t)
	for _, path := range legacyRoutes {
		settle(full, http.MethodGet, path)
	}
	if len(*legacyHits) != len(legacyRoutes) {
		t.Fatalf("scenario broken: the full composition's legacy handler saw %v, want every one of %v", *legacyHits, legacyRoutes)
	}

	lan, workflowHits := lanProbe()
	variants := []string{"/workflow/../process-runs", "//process-runs", "/Process-Runs", "/workflow%2F..%2Fprocess-runs", "/./process-runs", "/x/../process-runs", "/%70rocess-runs", "/Health", "/RUNS", "/task-runs//7", "/task-runs/7/../../process-runs", "/ui/../process-runs", "/ui/../../process-runs"}
	for _, path := range append(legacyRoutes, variants...) {
		for _, method := range allMethods {
			if got := settle(lan, method, path); got != http.StatusNotFound {
				t.Errorf("%s %s answered %d on the LAN, want 404", method, path, got)
			}
		}
	}
	if len(*workflowHits) != 0 {
		t.Fatalf("the workflow handler was reached with %v by paths outside its prefix", *workflowHits)
	}
}

func TestTheLANCompositionServesTheSameHandlersAsTheFullOne(t *testing.T) {
	lan, workflowHits := lanProbe()
	full, _ := composedProbe(t)

	for _, method := range allMethods {
		for _, path := range []string{"/workflow/", "/workflow/x", "/workflow/runs", "/workflow/processes/1"} {
			response := httptest.NewRecorder()
			lan.ServeHTTP(response, httptest.NewRequest(method, path, nil))
			if response.Code != http.StatusTeapot {
				t.Errorf("%s %s answered %d on the LAN, want the workflow handler's answer", method, path, response.Code)
			}
		}
	}
	if want := len(allMethods) * 4; len(*workflowHits) != want {
		t.Fatalf("the workflow handler saw %d requests, want %d", len(*workflowHits), want)
	}

	for _, path := range []string{"/ui/", "/ui/index.html", "/ui/missing.js", "/ui"} {
		onLAN, onFull := httptest.NewRecorder(), httptest.NewRecorder()
		lan.ServeHTTP(onLAN, httptest.NewRequest(http.MethodGet, path, nil))
		full.ServeHTTP(onFull, httptest.NewRequest(http.MethodGet, path, nil))
		if onLAN.Code != onFull.Code || onLAN.Body.String() != onFull.Body.String() || !reflect.DeepEqual(onLAN.Header(), onFull.Header()) {
			t.Errorf("%s answered %d on the LAN and %d on the full composition", path, onLAN.Code, onFull.Code)
		}
	}
	served := httptest.NewRecorder()
	lan.ServeHTTP(served, httptest.NewRequest(http.MethodGet, "/ui/", nil))
	if served.Code != http.StatusOK || served.Header().Get("Content-Security-Policy") == "" || served.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("/ui/ on the LAN answered %d without the security headers", served.Code)
	}
}

func TestTheLANCompositionIsBuiltFromTheWorkflowHandlerAlone(t *testing.T) {
	handlerType := reflect.TypeOf((*http.Handler)(nil)).Elem()
	build := reflect.TypeOf(composeLANMux)
	if build.NumIn() != 1 || build.In(0) != handlerType || build.NumOut() != 1 {
		t.Fatalf("composeLANMux is %v, want one workflow handler in and one handler out, with no legacy handler to receive", build)
	}
}

func TestALANBindFailureIsLoggedAndLoopbackKeepsServing(t *testing.T) {
	taken := listenLoopback(t)
	if _, err := net.Listen("tcp", taken.Addr().String()); err == nil {
		t.Fatal("scenario broken: the address was not in use")
	}

	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	if lan := listenLAN(taken.Addr().String(), http.NewServeMux(), logger); lan != nil {
		t.Fatal("a bind failure produced a LAN endpoint")
	}
	if !strings.Contains(log.String(), "level=ERROR") || !strings.Contains(log.String(), taken.Addr().String()) {
		t.Fatalf("the failure was logged as %q, want an error naming the address", log.String())
	}

	main := listenLoopback(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveAndDrain(ctx, endpoint{main, mux}, nil, nil, logger, 0, nil) }()
	response, err := bounded.Get("http://" + main.Addr().String() + "/health")
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("loopback /health: %v %v", response, err)
	}
	response.Body.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestBothListenersServeAndOneSignalStopsBoth(t *testing.T) {
	main, lan := listenLoopback(t), listenLoopback(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	answer := func(text string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(text)) })
	}
	go func() {
		done <- serveAndDrain(ctx, endpoint{main, answer("main")}, &endpoint{lan, answer("lan")}, nil, quietLogger(), 0, nil)
	}()
	for listener, want := range map[net.Listener]string{main: "main", lan: "lan"} {
		response, err := bounded.Get("http://" + listener.Addr().String() + "/")
		if err != nil {
			t.Fatalf("the %s listener did not answer: %v", want, err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if string(body) != want {
			t.Fatalf("the %s listener answered %q", want, body)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, listener := range []net.Listener{main, lan} {
		if conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second); err == nil {
			conn.Close()
			t.Fatalf("%s still accepts after shutdown", listener.Addr())
		}
	}
}

func TestARunInFlightOnTheLANListenerIsDrainedAndRecordedAtShutdown(t *testing.T) {
	store := &slowStore{}
	runs := workflow.NewRuns(store, 1, nil)
	main, lan := listenLoopback(t), listenLoopback(t)

	started, release := make(chan struct{}), make(chan struct{})
	lanHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaProcessRuns, Request: process.Request{Arguments: map[string]any{}}, Response: process.Response{Status: "completed"}})
		w.WriteHeader(http.StatusOK)
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serveAndDrain(ctx, endpoint{main, http.NewServeMux()}, &endpoint{lan, lanHandler}, runs, quietLogger(), 0, nil)
	}()

	answered := make(chan int, 1)
	go func() {
		response, err := bounded.Get("http://" + lan.Addr().String() + "/")
		if err != nil {
			answered <- -1
			return
		}
		response.Body.Close()
		answered <- response.StatusCode
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the LAN handler was never reached")
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	close(release)

	var code int
	select {
	case code = <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("the in-flight LAN request never answered")
	}
	if code != http.StatusOK {
		t.Fatalf("the in-flight LAN request answered %d", code)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.written != 1 {
		t.Fatalf("%d of 1 in-flight LAN run records were written when the service returned", store.written)
	}
}

func TestRunFeedsTheLANListenerFromTheLANCompositionOnly(t *testing.T) {
	var legacyHits, workflowHits []string
	legacy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyHits = append(legacyHits, r.URL.Path)
		w.WriteHeader(http.StatusOK)
	})
	workflowRoutes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workflowHits = append(workflowHits, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	main, lan := wireEndpoints(listenLoopback(t), "127.0.0.1:0", true, workflowRoutes, legacy, quietLogger())
	if lan == nil {
		t.Fatal("scenario broken: no LAN endpoint was wired")
	}
	t.Cleanup(func() { lan.ln.Close() })

	if got := settle(main.handler, http.MethodGet, "/process-runs"); got != http.StatusOK || len(legacyHits) != 1 {
		t.Fatalf("scenario broken: the main endpoint answered %d with legacy hits %v", got, legacyHits)
	}
	if got := settle(lan.handler, http.MethodGet, "/process-runs"); got != http.StatusNotFound {
		t.Errorf("/process-runs answered %d on the LAN endpoint, want 404", got)
	}
	if got := settle(lan.handler, http.MethodGet, "/workflow/x"); got != http.StatusTeapot || len(workflowHits) != 1 {
		t.Errorf("/workflow/x answered %d on the LAN endpoint with workflow hits %v", got, workflowHits)
	}
	if len(legacyHits) != 1 {
		t.Errorf("the legacy handler was reached from the LAN endpoint: %v", legacyHits)
	}

	_, disabled := wireEndpoints(listenLoopback(t), "127.0.0.1:0", false, workflowRoutes, legacy, quietLogger())
	if disabled != nil {
		t.Error("a LAN endpoint was wired although the LAN listener is disabled")
	}
}

func TestTheShutdownGraceMayBeUnsetOrRaisedButNotSetBelowWhatALegacyRunNeeds(t *testing.T) {
	for _, ok := range []time.Duration{0, server.MinShutdownGrace, 2 * time.Hour} {
		if err := checkShutdownGrace(ok); err != nil {
			t.Errorf("a grace of %v was refused: %v", ok, err)
		}
	}
	err := checkShutdownGrace(server.MinShutdownGrace - time.Second)
	if err == nil || !strings.Contains(err.Error(), "PROCESSOR_SHUTDOWN_GRACE") || !strings.Contains(err.Error(), server.MinShutdownGrace.String()) {
		t.Fatalf("a grace one second under the floor gave %v, want an error naming the variable and the minimum", err)
	}
}

func TestTheConfiguredGraceReachesTheDrainOfEachListener(t *testing.T) {
	main, lan := listenLoopback(t), listenLoopback(t)
	started := make(chan struct{}, 2)
	causes := map[string]chan error{"main": make(chan error, 1), "lan": make(chan error, 1)}
	holding := func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started <- struct{}{}
			<-r.Context().Done()
			causes[name] <- context.Cause(r.Context())
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serveAndDrain(ctx, endpoint{main, holding("main")}, &endpoint{lan, holding("lan")}, nil, quietLogger(), 50*time.Millisecond, nil)
	}()
	for _, listener := range []net.Listener{main, lan} {
		go func() {
			if response, err := bounded.Get("http://" + listener.Addr().String() + "/"); err == nil {
				response.Body.Close()
			}
		}()
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("a run was not in flight on each listener, so no drain was observed")
		}
	}
	cancel()
	for name, cause := range causes {
		select {
		case got := <-cause:
			if !errors.Is(got, runhttp.ErrShutdown) {
				t.Errorf("the %s listener cancelled its run with %v, want the shutdown cause", name, got)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("the %s listener never cancelled its run: the configured grace did not reach its drain", name)
		}
	}
	<-done
}
