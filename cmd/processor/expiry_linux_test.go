package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRun_RunRetention_DeletesExpiredRecordsOnlyWhenItIsSet(t *testing.T) {
	for name, c := range map[string]struct {
		retention string
		want      []string
	}{
		"set":   {"336h", []string{"/api/nodes/41"}},
		"unset": {"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var deleted []string
			var expiryListings, runListings int
			graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case r.Method == http.MethodDelete:
					deleted = append(deleted, r.URL.Path)
				case r.URL.Query().Has("createdTo"):
					expiryListings++
					io.WriteString(w, `{"result":[{"id":41,"type":"process-run","name":"run-0123456789abcdef0123456789abcdef","rootNodeId":77,"created":"2020-01-01T00:00:00.0000000"}]}`)
				default:
					runListings++
					io.WriteString(w, `{"result":[]}`)
				}
			}))
			defer graph.Close()
			runEntryEnv(t, "localhost:0")
			t.Setenv("PROCESSOR_DIVOID_URL", graph.URL)
			t.Setenv("PROCESSOR_RUN_RETENTION", c.retention)
			if c.retention == "" {
				os.Unsetenv("PROCESSOR_RUN_RETENTION")
			}

			log := &lockedLog{}
			code := make(chan int, 1)
			go func() { code <- run(log) }()
			entryAddr := log.await(t, `msg=listening listener=runs addr=(\S+)`)

			request, err := http.NewRequest(http.MethodGet, "http://"+entryAddr+"/workflow/runs", nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer fixture-token")
			client := &http.Client{Timeout: bounded.Timeout, Transport: &http.Transport{DisableKeepAlives: true}}
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if c.want != nil {
				log.await(t, `msg="run records expired" deleted=(1) failed=0`)
			}

			interrupt(t)
			select {
			case got := <-code:
				if got != 0 {
					t.Fatalf("exit code = %d; log=%s", got, log.String())
				}
			case <-time.After(4 * time.Second):
				t.Fatal("the service did not stop on the signal")
			}

			mu.Lock()
			defer mu.Unlock()
			if runListings != 1 {
				t.Fatalf("scenario broken: the run list reached the graph %d times", runListings)
			}
			if !slices.Equal(deleted, c.want) || expiryListings != len(c.want) {
				t.Fatalf("deleted %v after %d expiry listings, want %v", deleted, expiryListings, c.want)
			}
			if kept := strings.Contains(log.String(), `msg="run records are kept, PROCESSOR_RUN_RETENTION is not set"`); kept != (c.want == nil) {
				t.Fatalf("kept line present %v; log=%s", kept, log.String())
			}
		})
	}
}
