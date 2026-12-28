package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/setup"
)

type lockedLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func (l *lockedLog) await(t *testing.T, pattern string) string {
	t.Helper()
	expression := regexp.MustCompile(pattern)
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		if found := expression.FindStringSubmatch(l.String()); found != nil {
			return found[1]
		}
	}
	t.Fatalf("the log never carried %s; log=%s", pattern, l.String())
	return ""
}

func interrupt(t *testing.T) {
	t.Helper()
	self, err := os.FindProcess(os.Getpid())
	if err == nil {
		err = self.Signal(os.Interrupt)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestARunStartedOnTheRunEntryRunsOnTheServiceEngineAndIsRecordedBeforeTheServiceReturns(t *testing.T) {
	var mu sync.Mutex
	var asked, writes []string
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == http.MethodGet:
			time.Sleep(200 * time.Millisecond)
			mu.Lock()
			asked = append(asked, r.URL.Query().Get("id"))
			mu.Unlock()
			io.WriteString(w, `{"result":[]}`)
		case r.URL.Path == "/api/nodes":
			io.WriteString(w, `{"id":5}`)
		default:
			if r.Method == http.MethodPatch {
				time.Sleep(300 * time.Millisecond)
			}
			mu.Lock()
			writes = append(writes, r.Method+" "+r.URL.Path+" "+string(body))
			mu.Unlock()
		}
	}))
	defer graph.Close()
	runEntryEnv(t, "localhost:0")
	t.Setenv("PROCESSOR_DIVOID_URL", graph.URL)

	log := &lockedLog{}
	code := make(chan int, 1)
	go func() { code <- run(log) }()
	entryAddr := log.await(t, `msg=listening listener=runs addr=(\S+)`)
	stopped := false
	stop := func() {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		interrupt(t)
		select {
		case got := <-code:
			if got != 0 {
				t.Errorf("exit code = %d; log=%s", got, log.String())
			}
		case <-time.After(4 * time.Second):
			t.Error("the service did not stop on the signal")
		}
	}
	defer stop()

	request, err := http.NewRequest(http.MethodPost, "http://"+entryAddr+"/workflow/runs", strings.NewReader(`{"processId":424242,"arguments":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer fixture-token")
	client := &http.Client{Timeout: bounded.Timeout, Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var started struct {
		RunID    string
		Response struct {
			Status string
			Error  struct{ Code string }
		}
	}
	err = json.NewDecoder(response.Body).Decode(&started)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusBadRequest || started.RunID == "" {
		t.Fatalf("the run entry answered %d %+v (%v), want the engine's answer for a process the graph does not have", response.StatusCode, started, err)
	}
	if got := started.Response.Error.Code; got != "invalid_definition" {
		t.Fatalf("the run failed with %q, want invalid_definition: the engine reads the graph and is not cancelled", got)
	}
	stop()

	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(asked, "424242") {
		t.Errorf("the engine never asked the graph for the process: %v", asked)
	}
	var stored []string
	for _, write := range writes {
		content, ok := strings.CutPrefix(write, "POST /api/nodes/5/content ")
		if !ok {
			continue
		}
		var record struct{ RunID, Status string }
		if err := json.Unmarshal([]byte(content), &record); err != nil {
			t.Fatalf("a stored record is not JSON: %v: %s", err, content)
		}
		stored = append(stored, record.RunID+" "+record.Status)
	}
	if want := []string{started.RunID + " running", started.RunID + " failed"}; !slices.Equal(stored, want) {
		t.Errorf("stored records when the service returned = %v, want %v", stored, want)
	}
	if len(writes) == 0 || writes[len(writes)-1] != `PATCH /api/nodes/5 [{"op":"replace","path":"/status","value":"failed"}]` {
		t.Errorf("the last write is not the end status of run %s: %v", started.RunID, writes)
	}
}

func TestAForgedLocalHostNameWithASetupCookieIsRefusedOnTheRunEntry(t *testing.T) {
	runEntryEnv(t, "localhost:0")
	auth, err := setup.NewLocalAuth("http://localhost:8080", "fixture-token")
	if err != nil {
		t.Fatal(err)
	}
	log := &lockedLog{}
	code := make(chan int, 1)
	go func() { code <- run(log, &setup.Serving{Auth: auth}) }()
	mainAddr := log.await(t, `msg=listening addr=(\S+)`)
	entryAddr := log.await(t, `msg=listening listener=runs addr=(\S+)`)
	defer func() {
		interrupt(t)
		select {
		case got := <-code:
			if got != 0 {
				t.Errorf("exit code = %d; log=%s", got, log.String())
			}
		case <-time.After(4 * time.Second):
			t.Error("the service did not stop on the signal")
		}
	}()

	client := &http.Client{Timeout: bounded.Timeout, Transport: &http.Transport{DisableKeepAlives: true}}
	send := func(addr, method, path, host string, cookie *http.Cookie) *http.Response {
		t.Helper()
		request, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader("not JSON"))
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		request.Header.Set("Origin", "http://"+host)
		if cookie != nil {
			request.AddCookie(cookie)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response
	}

	session := send(mainAddr, http.MethodGet, "/ui/session", "localhost:8080", nil)
	if session.StatusCode != http.StatusOK || len(session.Cookies()) != 1 {
		t.Fatalf("scenario broken: the main listener gave no setup cookie, status %d", session.StatusCode)
	}
	cookie := session.Cookies()[0]

	if got := send(mainAddr, http.MethodPost, "/workflow/runs", "localhost:8080", cookie).StatusCode; got != http.StatusBadRequest {
		t.Fatalf("scenario broken: the cookie does not open the main listener, it answered %d", got)
	}
	for _, host := range []string{"localhost:8080", "127.0.0.1:8080", "[::1]:8080"} {
		for _, route := range []struct{ method, path string }{{"POST", "/workflow/runs"}, {"GET", "/workflow/runs"}, {"GET", "/workflow/runs/0123456789abcdef0123456789abcdef"}, {"GET", "/ui/"}, {"GET", "/ui/session"}} {
			response := send(entryAddr, route.method, route.path, host, cookie)
			if response.StatusCode != http.StatusUnauthorized || len(response.Cookies()) != 0 {
				t.Errorf("%s %s as %s answered %d with %d cookies on the run entry, want 401 and none", route.method, route.path, host, response.StatusCode, len(response.Cookies()))
			}
		}
	}
}
