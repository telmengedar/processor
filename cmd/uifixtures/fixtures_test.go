package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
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

	for _, args := range [][]string{{"-bogus"}, {"stray"}, {"-fail-publish=sometimes"}, {"-delay=-1s"}, {"-delay=soon"}} {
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

type loopSummary struct {
	ID        int64
	Name      string
	Revisions int
	Current   struct {
		ID   int64
		Name string
	}
}

type loopView struct {
	ID      int64
	Name    string
	Current struct {
		ID   int64
		Name string
	}
	Integrity struct{ Status string }
	History   []struct {
		Revision int64
		Name     string
		BasedOn  int64
		Current  bool
	}
}

type failure struct {
	Error struct {
		Code    string
		Details struct {
			Current   int64
			Loop      int64
			Allocated []int64
		}
	}
}

func send(t *testing.T, server *httptest.Server, method, path, body string, into any) int {
	t.Helper()
	request, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer fixture")
	request.Header.Set("Content-Type", "application/json")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(into); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode
}

func loopNamed(t *testing.T, server *httptest.Server, name string) loopView {
	t.Helper()
	var list struct{ Loops []loopSummary }
	if status := call(t, server, "fixture", "/workflow/loops", &list); status != http.StatusOK {
		t.Fatalf("loop list answered %d", status)
	}
	for _, l := range list.Loops {
		if l.Name == name {
			var view loopView
			if status := call(t, server, "fixture", "/workflow/loops/"+strconv.FormatInt(l.ID, 10), &view); status != http.StatusOK {
				t.Fatalf("loop %q answered %d", name, status)
			}
			return view
		}
	}
	t.Fatalf("no loop named %q", name)
	return loopView{}
}

func adopt(t *testing.T, server *httptest.Server, name string, revision int64) (int, failure) {
	t.Helper()
	var refused failure
	status := send(t, server, http.MethodPost, "/workflow/loops", `{"name":"`+name+`","adopt":`+strconv.FormatInt(revision, 10)+`}`, &refused)
	return status, refused
}

func TestFixtureServerSeedsLoopsNewestFirstWithACurrentRevisionBehindTheNewest(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	var list struct{ Loops []loopSummary }
	if status := call(t, server, "fixture", "/workflow/loops", &list); status != http.StatusOK || len(list.Loops) != 4 {
		t.Fatalf("loop list: status %d, %d loops, want 4", status, len(list.Loops))
	}
	names := []string{list.Loops[0].Name, list.Loops[1].Name, list.Loops[2].Name, list.Loops[3].Name}
	if strings.Join(names, "|") != "Gangolf chat|Retry counter|Python transformation|Forms showcase" || list.Loops[0].Revisions != 3 || list.Loops[1].Revisions != 1 {
		t.Fatalf("loops %v with %d and %d revisions, want the seeded order and 3 and 1", names, list.Loops[0].Revisions, list.Loops[1].Revisions)
	}
	chat := loopNamed(t, server, "Gangolf chat")
	var newest, current int64
	for _, h := range chat.History {
		newest = max(newest, h.Revision)
		if h.Current {
			current = h.Revision
		}
	}
	if len(chat.History) != 3 || current == 0 || current == newest || chat.Current.ID != current || chat.Current.Name != "Gangolf chat \u00b7 r2" || chat.Integrity.Status != "loadable" {
		t.Fatalf("history %+v current %+v: want 3 revisions, current r2 loadable and not the newest", chat.History, chat.Current)
	}
	first := chat.History[0]
	for _, h := range chat.History {
		if h.BasedOn == 0 {
			first = h
		}
	}
	if first.Revision != processNamed(t, server, "Gangolf Chat v2") {
		t.Fatalf("the first revision %d is not the seeded Gangolf process", first.Revision)
	}
}

func TestFixtureServerSeedsAVersionOneRevisionInALoop(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	python := loopNamed(t, server, "Python transformation")
	var revision struct {
		Version   int
		Integrity struct{ Status string }
	}
	if status := call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(python.Current.ID, 10), &revision); status != http.StatusOK || revision.Version != 1 || revision.Integrity.Status != "loadable" {
		t.Fatalf("status %d, version %d, %q; want a loadable version 1 revision", status, revision.Version, revision.Integrity.Status)
	}
}

func TestFixtureServerMakesAnOlderRevisionCurrentAndRefusesAStaleBase(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	chat := loopNamed(t, server, "Gangolf chat")
	var newest int64
	for _, h := range chat.History {
		newest = max(newest, h.Revision)
	}
	path := "/workflow/loops/" + strconv.FormatInt(chat.ID, 10) + "/current"
	var stale failure
	body := func(target, base int64) string {
		return `{"revisionId":` + strconv.FormatInt(target, 10) + `,"baseRevision":` + strconv.FormatInt(base, 10) + `}`
	}
	if status := send(t, server, http.MethodPut, path, body(newest, newest), &stale); status != http.StatusConflict || stale.Error.Code != "revision_conflict" || stale.Error.Details.Current != chat.Current.ID {
		t.Fatalf("a stale base answered %d %+v, want 409 revision_conflict naming current %d", status, stale.Error, chat.Current.ID)
	}
	var moved loopView
	if status := send(t, server, http.MethodPut, path, body(newest, chat.Current.ID), &moved); status != http.StatusOK || moved.Current.ID != newest {
		t.Fatalf("make current answered %d with current %d, want 200 and %d", status, moved.Current.ID, newest)
	}
}

func TestFixtureServerAdoptsAFreeRevisionAndRefusesTheOthers(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	free := processNamed(t, server, "Counted workflow visit limit")
	if status, refused := adopt(t, server, "Gangolf chat", free); status != http.StatusConflict || refused.Error.Code != "loop_name_taken" {
		t.Fatalf("a taken name answered %d %q, want 409 loop_name_taken", status, refused.Error.Code)
	}
	var created struct{ Loop loopView }
	if status := send(t, server, http.MethodPost, "/workflow/loops", `{"name":"Gangolf","adopt":`+strconv.FormatInt(free, 10)+`}`, &created); status != http.StatusCreated || created.Loop.Current.ID != free {
		t.Fatalf("adopting a free revision under a name another loop only starts with answered %d, want 201", status)
	}
	cases := []struct {
		revision int64
		status   int
		code     string
	}{
		{processNamed(t, server, "Counted workflow retry"), http.StatusConflict, "revision_in_loop"},
		{processNamed(t, server, "Fixture batch process 01"), http.StatusConflict, "operator_managed"},
		{processNamed(t, server, "Counted workflow retry with a drifted member"), http.StatusUnprocessableEntity, "invalid_request"},
	}
	for _, c := range cases {
		if status, refused := adopt(t, server, "Another loop", c.revision); status != c.status || refused.Error.Code != c.code {
			t.Errorf("adopting %d answered %d %q, want %d %q", c.revision, status, refused.Error.Code, c.status, c.code)
		}
	}
}

func TestFixtureServerAnswersLoopsUnavailableWithoutLoopsAndAnEmptyListWithoutSeeds(t *testing.T) {
	t.Parallel()

	var refused failure
	if status := call(t, fixtureServer(t, options{token: "fixture", noLoops: true}), "fixture", "/workflow/loops", &refused); status != http.StatusServiceUnavailable || refused.Error.Code != "loops_unavailable" {
		t.Fatalf("no loops answered %d %q, want 503 loops_unavailable", status, refused.Error.Code)
	}
	var list struct{ Loops []loopSummary }
	if status := call(t, fixtureServer(t, options{token: "fixture", noLoopSeeds: true}), "fixture", "/workflow/loops", &list); status != http.StatusOK || list.Loops == nil || len(list.Loops) != 0 {
		t.Fatalf("no seeds answered %d with %v, want 200 and an empty list", status, list.Loops)
	}
}

func TestMemGraphFindsNodesByExactNameAndType(t *testing.T) {
	t.Parallel()

	g := newMemGraph()
	want := g.allocate("process", "Probe \u00b7 r1")
	g.allocate("process", "Probe \u00b7 r10")
	g.allocate("process-step", "Probe \u00b7 r1")
	found, err := g.FindNodes(context.Background(), "Probe \u00b7 r1", "process")
	if err != nil || len(found) != 1 || found[0].ID != want {
		t.Fatalf("found %+v, %v; want only node %d", found, err, want)
	}
}

func TestPublishingAFirstRevisionSkipsAnExistingRevisionName(t *testing.T) {
	t.Parallel()

	g := newMemGraph()
	g.allocate("process", "Mint \u00b7 r1")
	blueprint := process.WorkflowRetryExample()
	created, err := workflow.NewLoops(g, &workflow.Reader{Graph: g, Lister: g}, loopRoot).Create(context.Background(), workflow.NewLoop{Name: "Mint", Blueprint: &blueprint})
	if err != nil || created.Loop.Current.Name != "Mint \u00b7 r2" {
		t.Fatalf("created %q, %v; want the first free name Mint \u00b7 r2", created.Loop.Current.Name, err)
	}
}

type editable struct {
	loop      loopView
	blueprint json.RawMessage
}

func editableChat(t *testing.T, server *httptest.Server) editable {
	t.Helper()
	chat := loopNamed(t, server, "Gangolf chat")
	var revision struct {
		Version   int
		Blueprint json.RawMessage
	}
	if status := call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(chat.Current.ID, 10), &revision); status != http.StatusOK || revision.Version != 2 || len(revision.Blueprint) == 0 {
		t.Fatalf("the current revision answered %d, version %d, %d blueprint bytes; want an exported version 2 blueprint", status, revision.Version, len(revision.Blueprint))
	}
	return editable{chat, revision.Blueprint}
}

func (e editable) publish(t *testing.T, server *httptest.Server, into any) int {
	t.Helper()
	body := `{"baseRevision":` + strconv.FormatInt(e.loop.Current.ID, 10) + `,"blueprint":` + string(e.blueprint) + `,"note":"fixture"}`
	return send(t, server, http.MethodPost, "/workflow/loops/"+strconv.FormatInt(e.loop.ID, 10)+"/revisions", body, into)
}

func TestFixtureServerLetsTheExportedCurrentRevisionValidateAndPublishUnedited(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	chat := editableChat(t, server)
	var verdict struct{ Valid bool }
	if status := send(t, server, http.MethodPost, "/workflow/validate", string(chat.blueprint), &verdict); status != http.StatusOK || !verdict.Valid {
		t.Fatalf("validating the unedited export answered %d valid %v, want 200 true", status, verdict.Valid)
	}
	var published struct {
		Loop     loopView
		Revision struct{ ID int64 }
	}
	if status := chat.publish(t, server, &published); status != http.StatusCreated || published.Revision.ID == 0 || published.Loop.Current.ID != published.Revision.ID || len(published.Loop.History) != 4 {
		t.Fatalf("publishing answered %d with current %d revision %d and %d history entries, want 201 and a fourth revision made current", status, published.Loop.Current.ID, published.Revision.ID, len(published.Loop.History))
	}
}

func TestFixtureServerValidateNamesTheStepsThatUseTheChatInputsAndOutputs(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	chat := editableChat(t, server)
	var verdict struct {
		Valid bool
		Uses  struct{ Inputs, Outputs map[string][]string }
	}
	if status := send(t, server, http.MethodPost, "/workflow/validate", string(chat.blueprint), &verdict); status != http.StatusOK || !verdict.Valid {
		t.Fatalf("validating the unedited export answered %d valid %v, want 200 true", status, verdict.Valid)
	}
	want := map[string][]string{
		"message": {"recall_context", "assess_situation", "assess_again", "compose_response", "check_draft", "repair_response", "check_repair"},
		"persona": {"load_persona"},
		"reply":   {"return_draft", "return_repaired"},
	}
	got := map[string][]string{"message": verdict.Uses.Inputs["message"], "persona": verdict.Uses.Inputs["persona"], "reply": verdict.Uses.Outputs["reply"]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("uses %+v, want message, persona and reply used by exactly %v", got, want)
	}
}

func TestFixtureServerFailsAPublicationIncompleteOrUnverifiedAndMovesNothing(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		flag string
		code string
	}{{"incomplete", "publication_incomplete"}, {"unverified", "publication_unverified"}} {
		server := fixtureServer(t, options{token: "fixture", failPublish: c.flag})
		chat := editableChat(t, server)
		var refused failure
		if status := chat.publish(t, server, &refused); status != http.StatusBadGateway || refused.Error.Code != c.code || len(refused.Error.Details.Allocated) == 0 {
			t.Fatalf("-fail-publish=%s answered %d %q with %d allocated ids, want 502 %s naming what it left behind", c.flag, status, refused.Error.Code, len(refused.Error.Details.Allocated), c.code)
		}
		after := loopNamed(t, server, "Gangolf chat")
		if after.Current.ID != chat.loop.Current.ID || len(after.History) != len(chat.loop.History) {
			t.Errorf("-fail-publish=%s moved the loop: current %d with %d entries, was %d with %d", c.flag, after.Current.ID, len(after.History), chat.loop.Current.ID, len(chat.loop.History))
		}
		var created struct{ Loop loopView }
		free := processNamed(t, server, "Counted workflow visit limit")
		if status := send(t, server, http.MethodPost, "/workflow/loops", `{"name":"Adopted while failing","adopt":`+strconv.FormatInt(free, 10)+`}`, &created); status != http.StatusCreated {
			t.Errorf("-fail-publish=%s refused an adoption with %d, want it to affect publishing only", c.flag, status)
		}
	}
}

func TestFixtureServerNamesTheOwningLoopWhenARevisionIsAdoptedTwice(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	retry := loopNamed(t, server, "Retry counter")
	status, refused := adopt(t, server, "Second claim", retry.Current.ID)
	if status != http.StatusConflict || refused.Error.Code != "revision_in_loop" || refused.Error.Details.Loop != retry.ID {
		t.Fatalf("answered %d %q naming loop %d, want 409 revision_in_loop naming %d", status, refused.Error.Code, refused.Error.Details.Loop, retry.ID)
	}
}

func TestFixtureServerHoldsWorkflowAnswersBackButNotTheUIAndStillAppliesAnAbandonedWrite(t *testing.T) {
	t.Parallel()

	const delay = 400 * time.Millisecond
	server := fixtureServer(t, options{token: "fixture", delay: delay})
	start := time.Now()
	var list struct{ Loops []loopSummary }
	if status := call(t, server, "fixture", "/workflow/loops", &list); status != http.StatusOK || len(list.Loops) != 4 || time.Since(start) < delay {
		t.Fatalf("the loop list answered %d with %d loops after %v, want 200 and 4 loops after at least %v", status, len(list.Loops), time.Since(start), delay)
	}
	start = time.Now()
	if status := call(t, server, "", "/ui/", nil); status != http.StatusOK || time.Since(start) >= delay {
		t.Fatalf("the UI answered %d after %v, want 200 without the delay", status, time.Since(start))
	}
	chat := editableChat(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), delay/4)
	defer cancel()
	body := `{"baseRevision":` + strconv.FormatInt(chat.loop.Current.ID, 10) + `,"blueprint":` + string(chat.blueprint) + `}`
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/workflow/loops/"+strconv.FormatInt(chat.loop.ID, 10)+"/revisions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer fixture")
	if response, err := server.Client().Do(request); err == nil {
		response.Body.Close()
		t.Fatal("the answer arrived before the client gave up, so no response was lost")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		after := loopNamed(t, server, "Gangolf chat")
		if len(after.History) == 4 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the abandoned publish never landed: %d history entries", len(after.History))
		}
	}
}

func TestFixtureServerCarriesTheLoopLineageOnProcessReadsAndListRows(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	chat := loopNamed(t, server, "Gangolf chat")
	if len(chat.History) != 3 {
		t.Fatalf("the chat loop has %d revisions, want 3", len(chat.History))
	}
	type lineage struct {
		Loop        int64
		Predecessor int64
		Successors  []int64
	}
	reads := map[int64]lineage{}
	for _, h := range chat.History {
		var read lineage
		if status := call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(h.Revision, 10), &read); status != http.StatusOK {
			t.Fatalf("revision %d answered %d", h.Revision, status)
		}
		reads[h.Revision] = read
		if read.Loop != chat.ID || read.Predecessor != h.BasedOn {
			t.Errorf("revision %d read loop %d predecessor %d, want loop %d predecessor %d", h.Revision, read.Loop, read.Predecessor, chat.ID, h.BasedOn)
		}
	}
	var page struct {
		Processes []struct {
			ID         int64
			Loop       int64
			Successors []int64
		}
	}
	if status := call(t, server, "fixture", "/workflow/processes?count=200", &page); status != http.StatusOK {
		t.Fatalf("process list answered %d", status)
	}
	rows := 0
	for _, row := range page.Processes {
		read, member := reads[row.ID]
		if !member {
			continue
		}
		rows++
		if row.Loop != chat.ID || !slices.Equal(row.Successors, read.Successors) {
			t.Errorf("row %d carries loop %d successors %v, the read carries %v", row.ID, row.Loop, row.Successors, read.Successors)
		}
	}
	followed := 0
	for _, read := range reads {
		followed += len(read.Successors)
	}
	if rows != 3 || followed != 2 {
		t.Fatalf("%d of 3 revisions listed and %d successor links, want 3 and 2", rows, followed)
	}
}

func TestFixtureServerSeedsAFormsLoopWhoseToolsCarryEveryBadgeAndWhoseRevisionLoads(t *testing.T) {
	t.Parallel()

	server := fixtureServer(t, options{token: "fixture"})
	forms := loopNamed(t, server, "Forms showcase")
	var revision struct {
		Integrity struct{ Status string }
		Blueprint struct {
			Nodes []struct {
				Symbol string
				Type   string
				Body   json.RawMessage
			}
		}
	}
	if status := call(t, server, "fixture", "/workflow/processes/"+strconv.FormatInt(forms.Current.ID, 10), &revision); status != http.StatusOK || revision.Integrity.Status != "loadable" {
		t.Fatalf("status %d, %q; want a loadable revision", status, revision.Integrity.Status)
	}
	builtins := map[string]bool{}
	codeSteps, textMembers := 0, 0
	for _, node := range revision.Blueprint.Nodes {
		var body struct {
			Builtin string
			Kind    string
		}
		if node.Type == "process-tool" || node.Type == "process-step" {
			if err := json.Unmarshal(node.Body, &body); err != nil {
				t.Fatal(err)
			}
		}
		if node.Type == "process-tool" {
			builtins[body.Builtin] = true
		}
		if node.Type == "process-step" && body.Kind == "code" {
			codeSteps++
		}
		if node.Type == "memory-root" || node.Type == "memory-anchor" || node.Type == "process-step-code" {
			textMembers++
		}
	}
	if !builtins["memorize"] || !builtins["ask"] || codeSteps != 1 || textMembers != 3 {
		t.Fatalf("builtins %v, %d code steps, %d text members; want memorize and ask tools, one code step, and the root, anchor and step code", builtins, codeSteps, textMembers)
	}
}

func TestTheUICatalogueFixtureEqualsWhatTheEngineServesForTheFieldsTheFormsRead(t *testing.T) {
	t.Parallel()

	served, err := json.Marshal(workflow.NewCatalogue())
	if err != nil {
		t.Fatal(err)
	}
	var live map[string]any
	if err := json.Unmarshal(served, &live); err != nil {
		t.Fatal(err)
	}
	const path = "../../internal/server/ui/jstest/catalogue.json"
	read := map[string]any{}
	for _, name := range []string{"stepKinds", "builtinTools", "declarationTypes", "limits", "defaults", "bindingSources", "fieldShapes", "referenceRules", "memberTypes", "dataMembers", "transitionRules"} {
		read[name] = live[name]
	}
	if os.Getenv("UIFIXTURES_UPDATE") != "" {
		out, err := json.MarshalIndent(read, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(stored, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture) != len(read) {
		t.Fatalf("the fixture holds %d fields, want %d", len(fixture), len(read))
	}
	for name, want := range read {
		wantJSON, _ := json.Marshal(want)
		gotJSON, _ := json.Marshal(fixture[name])
		if string(wantJSON) != string(gotJSON) {
			t.Errorf("catalogue field %s differs from the engine: rerun with UIFIXTURES_UPDATE=1 to regenerate %s", name, path)
		}
	}
}
