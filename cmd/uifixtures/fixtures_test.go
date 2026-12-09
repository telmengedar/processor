package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func fixtureServer(t *testing.T, o options) *httptest.Server {
	t.Helper()
	handler, err := newHandler(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func call(t *testing.T, server *httptest.Server, token, path string, into any) int {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if into != nil {
		if err := json.NewDecoder(response.Body).Decode(into); err != nil {
			t.Fatal(err)
		}
	}
	return response.StatusCode
}

type processPage struct {
	Processes []struct {
		ID              int64
		Name            string
		OperatorManaged bool
	}
	Continue *int
}

type runPage struct {
	Runs []struct {
		RunID     string
		Status    string
		ErrorCode string
		Process   struct {
			ID   int64
			Name string
			Hash string
		}
	}
	Continue  *int
	Recording struct{ Enqueued, Written, Failed int }
}

func processNamed(t *testing.T, server *httptest.Server, name string) int64 {
	t.Helper()
	var page processPage
	if status := call(t, server, "fixture", "/workflow/processes?count=200", &page); status != http.StatusOK {
		t.Fatalf("process list answered %d", status)
	}
	for _, p := range page.Processes {
		if p.Name == name {
			return p.ID
		}
	}
	t.Fatalf("no process named %q", name)
	return 0
}

func TestFixtureServerServesTheEmbeddedUIAndRedirectsTheRoot(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	page, err := server.Client().Get(server.URL + "/ui/")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	body, _ := io.ReadAll(page.Body)
	if page.StatusCode != http.StatusOK || !strings.Contains(page.Header.Get("Content-Type"), "text/html") || len(body) == 0 {
		t.Fatalf("/ui/ answered %d %q with %d bytes", page.StatusCode, page.Header.Get("Content-Type"), len(body))
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	root, err := client.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	root.Body.Close()
	if root.StatusCode != http.StatusFound || root.Header.Get("Location") != "/ui/" {
		t.Fatalf("/ answered %d to %q, want a redirect to /ui/", root.StatusCode, root.Header.Get("Location"))
	}
}

func TestFixtureServerListsProcessesInPagesWithAnOperatorManagedRow(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	var first, second processPage
	if status := call(t, server, "fixture", "/workflow/processes", &first); status != http.StatusOK || first.Continue == nil || len(first.Processes) != 50 {
		t.Fatalf("first page: status %d, %d rows, cursor %v; want 50 rows and a cursor", status, len(first.Processes), first.Continue)
	}
	if status := call(t, server, "fixture", "/workflow/processes?continue="+strconv.Itoa(*first.Continue), &second); status != http.StatusOK || second.Continue != nil || len(second.Processes) == 0 {
		t.Fatalf("second page: status %d, %d rows, cursor %v; want a last page with rows", status, len(second.Processes), second.Continue)
	}
	managed := 0
	for _, p := range append(first.Processes, second.Processes...) {
		if p.OperatorManaged {
			managed++
		}
	}
	var empty processPage
	call(t, server, "fixture", "/workflow/processes?prefix=No%20such", &empty)
	if managed != 1 || len(empty.Processes) != 0 {
		t.Fatalf("%d operator-managed rows and %d rows for an unknown prefix, want 1 and 0", managed, len(empty.Processes))
	}
}

func TestFixtureServerExportsTheGangolfLoopAndDescribesTheDriftedRevision(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	var gangolf struct {
		Integrity struct{ Status string }
		Blueprint struct{ Nodes, Edges []json.RawMessage }
	}
	id := processNamed(t, server, "Gangolf Chat v2")
	if status := call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(id, 10), &gangolf); status != http.StatusOK || gangolf.Integrity.Status != "loadable" || len(gangolf.Blueprint.Nodes) != 20 || len(gangolf.Blueprint.Edges) != 27 {
		t.Fatalf("gangolf: status %d, %q, %d nodes, %d edges; want a loadable 20 nodes and 27 edges", status, gangolf.Integrity.Status, len(gangolf.Blueprint.Nodes), len(gangolf.Blueprint.Edges))
	}
	var drifted struct {
		Integrity struct{ Status, Code string }
		Members   []struct {
			Expected string `json:"expectedSha256"`
			Current  string `json:"currentSha256"`
		}
	}
	id = processNamed(t, server, "Counted workflow retry with a drifted member")
	if status := call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(id, 10), &drifted); status != http.StatusOK || drifted.Integrity.Status != "not_loadable" {
		t.Fatalf("drifted: status %d, %q; want a not_loadable revision", status, drifted.Integrity.Status)
	}
	mismatches := 0
	for _, m := range drifted.Members {
		if m.Current != "" && m.Current != m.Expected {
			mismatches++
		}
	}
	if mismatches != 1 {
		t.Fatalf("%d members with a changed hash, want exactly 1", mismatches)
	}
	var exception struct {
		Blueprint struct{ Exception string }
	}
	id = processNamed(t, server, "Counted workflow visit limit")
	if call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(id, 10), &exception); exception.Blueprint.Exception != "limit" {
		t.Fatalf("exception handler %q, want limit", exception.Blueprint.Exception)
	}
}

func TestFixtureServerRecordsRunsInPagesWithEveryStatusAndALoopingTrace(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	var first runPage
	if status := call(t, server, "fixture", "/workflow/runs", &first); status != http.StatusOK || first.Continue == nil || len(first.Runs) != 20 || first.Recording.Written != first.Recording.Enqueued || first.Recording.Failed != 0 {
		t.Fatalf("runs: status %d, %d rows, cursor %v, recording %+v; want 20 rows, a cursor and nothing lost", status, len(first.Runs), first.Continue, first.Recording)
	}
	var failed, unknown runPage
	call(t, server, "fixture", "/workflow/runs?status=failed", &failed)
	call(t, server, "fixture", "/workflow/runs?status=unknown", &unknown)
	if len(failed.Runs) != 1 || failed.Runs[0].ErrorCode != "script_failed" || len(unknown.Runs) != 1 || unknown.Runs[0].Status != "unknown" {
		t.Fatalf("failed %+v and unknown %+v, want one each", failed.Runs, unknown.Runs)
	}
	gangolf := processNamed(t, server, "Gangolf Chat v2")
	var own runPage
	call(t, server, "fixture", "/workflow/runs?process="+strconv.FormatInt(gangolf, 10), &own)
	if len(own.Runs) != 1 {
		t.Fatalf("%d runs of the gangolf process, want 1", len(own.Runs))
	}
	var record struct {
		Process struct{ Hash string }
		Trace   []struct {
			Key  string
			Edge *struct{ SourceID, TargetID int64 }
		}
	}
	if status := call(t, server, "fixture", "/workflow/runs/"+own.Runs[0].RunID, &record); status != http.StatusOK {
		t.Fatalf("run answered %d", status)
	}
	visits := map[string]int{}
	for i, row := range record.Trace {
		visits[row.Key]++
		if last := i == len(record.Trace)-1; last == (row.Edge != nil) {
			t.Errorf("row %d (%s): edge %v, want an edge on every row but the last", i, row.Key, row.Edge)
		}
	}
	if visits["execute_tool"] != 2 || visits["assess_again"] != 2 {
		t.Fatalf("visits %v, want the tool loop run twice", visits)
	}
	var revision struct {
		Process struct{ Hash string }
	}
	call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(gangolf, 10), &revision)
	if record.Process.Hash != revision.Process.Hash {
		t.Fatal("the recorded hash of the gangolf run differs from its revision")
	}
}

func TestFixtureServerRecordsARunWhoseHashDiffersFromItsRevisionAndOneTruncatedArgument(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	retry := processNamed(t, server, "Counted workflow retry")
	var revision struct {
		Process struct{ Hash string }
	}
	call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(retry, 10), &revision)
	var runs runPage
	call(t, server, "fixture", "/workflow/runs?process="+strconv.FormatInt(retry, 10)+"&count=100", &runs)
	stale := 0
	for _, r := range runs.Runs {
		if r.Process.Hash != revision.Process.Hash {
			stale++
		}
	}
	python := processNamed(t, server, "Python transformation")
	var pythonRuns runPage
	call(t, server, "fixture", "/workflow/runs?process="+strconv.FormatInt(python, 10)+"&status=completed", &pythonRuns)
	var record struct{ ArgumentsTruncated bool }
	if len(pythonRuns.Runs) != 1 {
		t.Fatalf("%d completed python runs, want 1", len(pythonRuns.Runs))
	}
	call(t, server, "fixture", "/workflow/runs/"+pythonRuns.Runs[0].RunID, &record)
	if stale != 1 || !record.ArgumentsTruncated {
		t.Fatalf("%d runs with a stale hash and truncated=%v, want 1 and true", stale, record.ArgumentsTruncated)
	}
}

func TestFixtureServerStatesTheTokenRunRecordingAndLossSwitches(t *testing.T) {
	t.Parallel()

	var envelope struct{ Error struct{ Code string } }
	normal := fixtureServer(t, options{token: "fixture"})
	if status := call(t, normal, "other", "/workflow/catalogue", &envelope); status != http.StatusUnauthorized || envelope.Error.Code != "unauthorized" {
		t.Fatalf("a wrong token answered %d %q, want 401 unauthorized", status, envelope.Error.Code)
	}
	if status := call(t, fixtureServer(t, options{}), "fixture", "/workflow/catalogue", &envelope); status != http.StatusServiceUnavailable || envelope.Error.Code != "workflow_api_unavailable" {
		t.Fatalf("an unconfigured API answered %d %q, want 503 workflow_api_unavailable", status, envelope.Error.Code)
	}
	if status := call(t, fixtureServer(t, options{token: "fixture", noRuns: true}), "fixture", "/workflow/runs", &envelope); status != http.StatusServiceUnavailable || envelope.Error.Code != "runs_unavailable" {
		t.Fatalf("a missing recorder answered %d %q, want 503 runs_unavailable", status, envelope.Error.Code)
	}
	var lossy runPage
	call(t, fixtureServer(t, options{token: "fixture", lossy: true}), "fixture", "/workflow/runs", &lossy)
	var whole runPage
	call(t, normal, "fixture", "/workflow/runs", &whole)
	if lossy.Recording.Failed != 1 || whole.Recording.Failed != 0 {
		t.Fatalf("lossy server failed %d writes and the normal one %d, want 1 and 0", lossy.Recording.Failed, whole.Recording.Failed)
	}
}

func TestFixtureServerNeverRunsAProcess(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/workflow/runs", strings.NewReader(`{"process":{"id":1},"arguments":{}}`))
	request.Header.Set("Authorization", "Bearer fixture")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	var after runPage
	call(t, server, "fixture", "/workflow/runs", &after)
	if response.StatusCode != http.StatusServiceUnavailable || after.Recording.Enqueued != 29 {
		t.Fatalf("starting a run answered %d with %d runs recorded, want 503 and the 29 seeded ones", response.StatusCode, after.Recording.Enqueued)
	}
}

func TestRunPrintsTheUIAddressServesItAndStopsWhenCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	done := make(chan int, 1)
	go func() {
		code := run(ctx, []string{"-addr", "127.0.0.1:0"}, writer, io.Discard)
		writer.Close()
		done <- code
	}()
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	address := strings.Fields(line)[1]
	if _, err := url.Parse(address); err != nil || !strings.HasPrefix(address, "http://127.0.0.1:") || !strings.HasSuffix(address, "/ui/") {
		t.Fatalf("printed %q, want the UI address", line)
	}
	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	cancel()
	go io.Copy(io.Discard, reader)
	if response.StatusCode != http.StatusOK || <-done != 0 {
		t.Fatalf("the UI answered %d, or the server did not stop cleanly", response.StatusCode)
	}
}

func TestRunRefusesUnknownFlagsAndStrayArguments(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"-bogus"}, {"stray"}} {
		if code := run(context.Background(), args, io.Discard, io.Discard); code != 2 {
			t.Errorf("%v exited %d, want 2", args, code)
		}
	}
}

func TestFixtureServerNarrowsRunsByCreationWindowFromInclusiveToExclusive(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	count := func(query string) int {
		t.Helper()
		var page runPage
		if status := call(t, server, "fixture", "/workflow/runs?count=100"+query, &page); status != http.StatusOK || page.Continue != nil {
			t.Fatalf("runs%s: status %d, cursor %v, want 200 and a single page", query, status, page.Continue)
		}
		return len(page.Runs)
	}
	total := count("")
	firstDay, secondDay := count("&to=2026-12-02T00:00:00Z"), count("&from=2026-12-02T00:00:00Z")
	if firstDay == 0 || secondDay == 0 || firstDay+secondDay != total {
		t.Fatalf("%d runs on the first day and %d on the second of %d, want both days populated and no run on neither", firstDay, secondDay, total)
	}
	const first = "2026-12-01T10:10:00Z"
	if before, at, after := count("&to="+first), count("&from="+first), count("&to=2026-12-01T10:10:01Z"); before != 0 || at != total || after != 1 {
		t.Fatalf("to the creation time of the first run gave %d runs (want 0), from it %d (want %d), to a second after it %d (want 1)", before, at, total, after)
	}
}
