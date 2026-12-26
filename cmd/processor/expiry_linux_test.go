package main

import (
	"fmt"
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
			aged := func(id int, age time.Duration) (string, time.Time) {
				created := time.Now().UTC().Add(-age)
				return fmt.Sprintf(`{"id":%d,"type":"process-run","name":"run-%032d","rootNodeId":77,"created":"%s"}`, id, id, created.Format("2006-01-02T15:04:05.0000000")), created
			}
			past, pastCreated := aged(41, 336*time.Hour+time.Minute)
			short, shortCreated := aged(42, 336*time.Hour-time.Minute)
			graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case r.Method == http.MethodDelete:
					deleted = append(deleted, r.URL.Path)
				case r.URL.Query().Has("createdTo"):
					expiryListings++
					before, err := time.Parse(time.RFC3339, r.URL.Query().Get("createdTo"))
					if err != nil {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					var rows []string
					if pastCreated.Before(before) {
						rows = append(rows, past)
					}
					if shortCreated.Before(before) {
						rows = append(rows, short)
					}
					fmt.Fprintf(w, `{"result":[%s]}`, strings.Join(rows, ","))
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
				log.await(t, `msg="run records expired" deleted=(\d+)`)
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
