package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

type captureStore struct {
	mu          sync.Mutex
	writes      []workflow.RunWrite
	leftover    error
	completing  func(context.Context) error
	afterListed func()
}

func (s *captureStore) WriteProcessRun(_ context.Context, run workflow.RunWrite) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes = append(s.writes, run)
	if s.leftover != nil {
		return 0, s.leftover
	}
	return int64(len(s.writes)), nil
}

func (s *captureStore) CompleteProcessRun(ctx context.Context, id int64, run workflow.RunWrite) error {
	if s.completing != nil {
		if err := s.completing(ctx); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes[id-1] = run
	return nil
}

func (s *captureStore) ListProcessRuns(_ context.Context, q workflow.RunQuery) (workflow.RunPage, error) {
	s.mu.Lock()
	var page workflow.RunPage
	for _, run := range s.writes {
		if (q.Name == "" || q.Name == run.Name) && (q.Status == "" || q.Status == run.Status) {
			page.Rows = append(page.Rows, workflow.RunRow{Name: run.Name, Content: string(run.Content), Status: run.Status})
		}
	}
	s.mu.Unlock()
	if s.afterListed != nil {
		s.afterListed()
	}
	return page, nil
}

func started(t *testing.T, runs *workflow.Runs) workflow.Finished {
	t.Helper()
	run, err := runs.Start(context.Background(), workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Started: time.Now(), Request: process.Request{ProcessID: 5, Arguments: map[string]any{"application": "a-7"}}})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func openRuns(t *testing.T, store workflow.RunStore) *workflow.Runs {
	t.Helper()
	runs := workflow.NewRuns(store, 1, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	return runs
}

func listedIDs(t *testing.T, runs *workflow.Runs, status string) []string {
	t.Helper()
	list, err := runs.List(context.Background(), workflow.RunFilter{Status: status, Count: 20})
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, run := range list.Runs {
		ids = append(ids, run.RunID+" "+run.Status)
	}
	return ids
}

func TestAStartedRunIsReadAsRunningWithItsProcessAndArguments(t *testing.T) {
	t.Parallel()
	runs := openRuns(t, &captureStore{})
	run := started(t, runs)
	record, err := runs.Get(context.Background(), run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	arguments, _ := record.Arguments.(map[string]any)
	if record.Status != "running" || record.Process.ID != 5 || arguments["application"] != "a-7" || record.StartedAt == "" || record.Error != nil || record.Output != nil {
		t.Fatalf("%+v", record)
	}
}

func TestARunWithNoEndReadsAsInterruptedOnceTheServiceHasRestarted(t *testing.T) {
	t.Parallel()
	store := &captureStore{}
	before := openRuns(t, store)
	lost := started(t, before)
	if got := listedIDs(t, before, ""); !slices.Equal(got, []string{lost.RunID + " running"}) {
		t.Fatalf("scenario broken: the service that started it lists %v", got)
	}
	after := openRuns(t, store)
	current := started(t, after)
	if got := listedIDs(t, after, ""); !slices.Equal(got, []string{lost.RunID + " interrupted", current.RunID + " running"}) {
		t.Fatalf("list %v", got)
	}
	if got := listedIDs(t, after, "interrupted"); !slices.Equal(got, []string{lost.RunID + " interrupted"}) {
		t.Fatalf("interrupted filter %v", got)
	}
	if got := listedIDs(t, after, "running"); !slices.Equal(got, []string{current.RunID + " running"}) {
		t.Fatalf("running filter %v", got)
	}
	if record, err := after.Get(context.Background(), lost.RunID); err != nil || record.Status != "interrupted" {
		t.Fatalf("read %+v %v", record, err)
	}
}

func TestACompletedRunKeepsItsStatusAfterARestart(t *testing.T) {
	t.Parallel()
	store := &captureStore{}
	before := workflow.NewRuns(store, 1, nil)
	run := started(t, before)
	run.Response = process.Response{Status: "completed", Output: map[string]any{"reply": "x"}}
	before.Record(run)
	before.Close(context.Background())
	if stats := before.Stats(); stats.Written != 1 || len(store.writes) != 1 {
		t.Fatalf("scenario broken: %+v with %d records", stats, len(store.writes))
	}
	after := openRuns(t, store)
	if got := listedIDs(t, after, ""); !slices.Equal(got, []string{run.RunID + " completed"}) {
		t.Fatalf("list %v", got)
	}
}

func statusOf(t *testing.T, runs *workflow.Runs, run workflow.Finished) string {
	t.Helper()
	record, err := runs.Get(context.Background(), run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	return record.Status
}

func ended(run workflow.Finished) workflow.Finished {
	run.Response = process.Response{Status: "completed"}
	return run
}

func stalled() (*captureStore, chan struct{}, chan struct{}) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	return &captureStore{completing: func(context.Context) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return nil
	}}, entered, release
}

func TestARunWhoseCompletionIsLostReadsAsInterruptedAtOnce(t *testing.T) {
	t.Parallel()
	runs := workflow.NewRuns(&captureStore{completing: func(context.Context) error { return errors.New("graph down") }}, 1, nil)
	run := started(t, runs)
	runs.Record(ended(run))
	runs.Close(context.Background())
	if stats := runs.Stats(); stats.Failed != 1 {
		t.Fatalf("scenario broken: %+v", stats)
	}
	if got := listedIDs(t, runs, ""); !slices.Equal(got, []string{run.RunID + " interrupted"}) {
		t.Fatalf("list %v", got)
	}
	if got := listedIDs(t, runs, "running"); len(got) != 0 {
		t.Fatalf("running filter %v", got)
	}
}

func TestARunDroppedByAFullQueueReadsAsInterruptedAtOnce(t *testing.T) {
	t.Parallel()
	store, entered, release := stalled()
	runs := openRuns(t, store)
	first, last := started(t, runs), started(t, runs)
	runs.Record(ended(first))
	<-entered
	for range 64 {
		runs.Record(workflow.Finished{RunID: workflow.NewRunID()})
	}
	runs.Record(ended(last))
	defer close(release)
	if stats := runs.Stats(); stats.DroppedQueue != 1 {
		t.Fatalf("scenario broken: %+v", stats)
	}
	if got, queued := statusOf(t, runs, last), statusOf(t, runs, first); got != "interrupted" || queued != "running" {
		t.Fatalf("dropped %s, still being written %s", got, queued)
	}
}

func TestARunHandedToAClosedRecorderReadsAsInterruptedAtOnce(t *testing.T) {
	t.Parallel()
	runs := workflow.NewRuns(&captureStore{}, 1, nil)
	run := started(t, runs)
	runs.Close(context.Background())
	runs.Record(ended(run))
	if got := statusOf(t, runs, run); got != "interrupted" || runs.Stats().DroppedShutdown != 1 {
		t.Fatalf("%s %+v", got, runs.Stats())
	}
}

func TestRunsLeftWhenTheDrainBoundEndsReadAsInterrupted(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{}, 1)
	runs := workflow.NewRuns(&captureStore{completing: func(ctx context.Context) error {
		entered <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}}, 1, nil)
	first, second := started(t, runs), started(t, runs)
	runs.Record(ended(first))
	runs.Record(ended(second))
	<-entered
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	runs.Close(gone)
	if stats := runs.Stats(); stats.Failed != 1 || stats.DroppedShutdown != 1 {
		t.Fatalf("scenario broken: %+v", stats)
	}
	if got := listedIDs(t, runs, ""); !slices.Equal(got, []string{first.RunID + " interrupted", second.RunID + " interrupted"}) {
		t.Fatalf("list %v", got)
	}
}

func TestAReleasedRunReadsAsInterruptedUnlessItWasHandedOver(t *testing.T) {
	t.Parallel()
	store, _, release := stalled()
	runs := openRuns(t, store)
	abandoned, handed := started(t, runs), started(t, runs)
	runs.Record(ended(handed))
	defer close(release)
	runs.Release(abandoned)
	runs.Release(handed)
	if first, second := statusOf(t, runs, abandoned), statusOf(t, runs, handed); first != "interrupted" || second != "running" {
		t.Fatalf("abandoned %s, handed over %s", first, second)
	}
}

func TestARefusedRunWhoseRecordStayedBehindReadsAsInterrupted(t *testing.T) {
	t.Parallel()
	store := &captureStore{leftover: errors.New("answer lost")}
	runs := openRuns(t, store)
	run, err := runs.Start(context.Background(), workflow.Finished{RunID: workflow.NewRunID(), Request: process.Request{ProcessID: 5}})
	if !errors.Is(err, workflow.ErrGraphUnavailable) || len(store.writes) != 1 {
		t.Fatalf("scenario broken: %v with %d records", err, len(store.writes))
	}
	if got := statusOf(t, runs, run); got != "interrupted" {
		t.Fatalf("%s", got)
	}
}

func TestAListingAskedBeforeACompletionWasWrittenDoesNotReadTheRunAsInterrupted(t *testing.T) {
	t.Parallel()
	store, _, release := stalled()
	runs := workflow.NewRuns(store, 1, nil)
	run := started(t, runs)
	runs.Record(ended(run))
	store.afterListed = func() {
		close(release)
		runs.Close(context.Background())
	}
	got := listedIDs(t, runs, "")
	if runs.Stats().Written != 1 || !slices.Equal(got, []string{run.RunID + " running"}) {
		t.Fatalf("list %v %+v", got, runs.Stats())
	}
}

func TestAnEndedRunReadsAsRunningForNoLongerThanItsBoundWhileItsCompletionWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store, entered, release := stalled()
		runs := workflow.NewRuns(store, 1, nil)
		run := started(t, runs)
		runs.Record(ended(run))
		<-entered
		time.Sleep(59 * time.Second)
		if got := statusOf(t, runs, run); got != "running" {
			t.Errorf("within the bound: %s", got)
		}
		time.Sleep(2 * time.Second)
		if got := statusOf(t, runs, run); got != "interrupted" {
			t.Errorf("past the bound: %s", got)
		}
		close(release)
		runs.Close(context.Background())
		if got := statusOf(t, runs, run); got != "completed" {
			t.Errorf("once written: %s", got)
		}
	})
}

func TestARunStillExecutingReadsAsRunningHoweverLongOthersTakeToEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		runs := workflow.NewRuns(&captureStore{}, 1, nil)
		long := started(t, runs)
		for range 2 {
			time.Sleep(time.Hour)
			runs.Record(ended(started(t, runs)))
		}
		if got := statusOf(t, runs, long); got != "running" {
			t.Errorf("%s", got)
		}
		runs.Close(context.Background())
	})
}

func recordedWith(t *testing.T, text string) workflow.RunRecord {
	t.Helper()
	store := &captureStore{}
	runs := workflow.NewRuns(store, 1, nil)
	runs.Record(workflow.Finished{RunID: workflow.NewRunID(), Via: workflow.ViaWorkflow, Request: process.Request{Arguments: map[string]any{"k": text}}, Response: process.Response{Status: "completed", Output: map[string]any{"k": text}}})
	runs.Close(context.Background())
	if len(store.writes) != 1 {
		t.Fatalf("scenario broken: %d records written", len(store.writes))
	}
	var record workflow.RunRecord
	if err := json.Unmarshal(store.writes[0].Content, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestAValueSerialisingToExactlyTheBoundIsStoredWholeAndOneByteMoreIsTruncated(t *testing.T) {
	t.Parallel()
	const envelope = len(`{"k":""}`)
	exact := recordedWith(t, strings.Repeat("a", workflow.RunBoundBytes-envelope))
	if exact.ArgumentsTruncated || exact.OutputTruncated {
		t.Fatal("a value of exactly the bound was flagged as truncated")
	}
	if args, ok := exact.Arguments.(map[string]any); !ok || len(args["k"].(string)) != workflow.RunBoundBytes-envelope {
		t.Fatalf("a value of exactly the bound was not stored whole: %T", exact.Arguments)
	}
	over := recordedWith(t, strings.Repeat("a", workflow.RunBoundBytes-envelope+1))
	text, isText := over.Arguments.(string)
	if !over.ArgumentsTruncated || !over.OutputTruncated || !isText || len(text) != workflow.RunBoundBytes {
		t.Fatalf("one byte over the bound: truncated=%v/%v stored=%T len=%d", over.ArgumentsTruncated, over.OutputTruncated, over.Arguments, len(text))
	}
}
