package workflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/telmengedar/processor/internal/process"
)

// RunBoundBytes is the serialised size beyond which a run's arguments or output are stored truncated.
const RunBoundBytes = 16 << 10

// Via names the entry point that started a recorded run.
const (
	ViaProcessRuns = "process-runs"
	ViaWorkflow    = "workflow"
)

// StatusUnknown is the status of a run node that carries none.
const StatusUnknown = "unknown"

const (
	runQueueSize  = 64
	runWriteBound = 30 * time.Second
	runNamePrefix = "run-"
)

var runIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ErrRunNotFound reports that no run record carries the requested id.
var ErrRunNotFound = errors.New("run not found")

// RunWrite is one run record handed to the graph, with the root it is filed under, the status it carries and the process root it links to (zero for none).
type RunWrite struct {
	Root    int64
	Name    string
	Status  string
	Content []byte
	Process int64
}

// RunQuery selects one page of run nodes by exact name, status, linked process and creation window; an empty field leaves its dimension open.
type RunQuery struct {
	Root     int64
	Name     string
	Status   string
	Process  int64
	From     string
	To       string
	Count    int
	Continue int
}

// RunRow is one run node as the graph lists it, with the status property of the node.
type RunRow struct {
	Name    string
	Content string
	Status  string
}

// RunPage is one page of run rows with the cursor of the next page, if any.
type RunPage struct {
	Rows     []RunRow
	Continue *int
}

// RunStore files and lists run records in the graph.
type RunStore interface {
	WriteProcessRun(context.Context, RunWrite) error
	ListProcessRuns(context.Context, RunQuery) (RunPage, error)
}

// RunRecord is the durable body of one recorded run.
type RunRecord struct {
	RunID              string           `json:"runId"`
	Process            process.Identity `json:"process"`
	Via                string           `json:"via"`
	StartedAt          string           `json:"startedAt"`
	ElapsedMS          int64            `json:"elapsedMs"`
	Status             string           `json:"status"`
	Error              *process.Error   `json:"error,omitempty"`
	Arguments          any              `json:"arguments"`
	ArgumentsTruncated bool             `json:"argumentsTruncated,omitempty"`
	Output             any              `json:"output,omitempty"`
	OutputTruncated    bool             `json:"outputTruncated,omitempty"`
	Trace              []process.Trace  `json:"trace"`
}

// RunSummary is one row of the run list.
type RunSummary struct {
	RunID     string           `json:"runId"`
	Process   process.Identity `json:"process"`
	Via       string           `json:"via"`
	StartedAt string           `json:"startedAt"`
	ElapsedMS int64            `json:"elapsedMs"`
	Status    string           `json:"status"`
	ErrorCode string           `json:"errorCode,omitempty"`
}

// RunStats counts what the recorder has done since it started.
type RunStats struct {
	Enqueued        int64 `json:"enqueued"`
	Written         int64 `json:"written"`
	Failed          int64 `json:"failed"`
	DroppedQueue    int64 `json:"droppedQueueFull"`
	DroppedShutdown int64 `json:"droppedShutdown"`
}

// RunList is one page of run summaries with the cursor of the next page and the recorder's counters.
type RunList struct {
	Runs      []RunSummary `json:"runs"`
	Continue  *int         `json:"continue,omitempty"`
	Recording RunStats     `json:"recording"`
}

// RunFilter narrows the run list; an empty field leaves its dimension open.
type RunFilter struct {
	Status   string
	Process  int64
	From     string
	To       string
	Count    int
	Continue int
}

// Finished is a run that has ended, as the handler that ran it hands it over.
type Finished struct {
	RunID    string
	Via      string
	Started  time.Time
	Elapsed  time.Duration
	Request  process.Request
	Response process.Response
}

// Runs records finished runs through one bounded background writer and reads them back.
type Runs struct {
	store  RunStore
	root   int64
	logger *slog.Logger

	mu     sync.RWMutex
	closed bool
	queue  chan Finished
	done   chan struct{}

	ctx    context.Context
	cancel context.CancelFunc
	stop   atomic.Bool

	enqueued        atomic.Int64
	written         atomic.Int64
	failed          atomic.Int64
	droppedQueue    atomic.Int64
	droppedShutdown atomic.Int64
}

// NewRuns starts the writer for records filed under root in store.
func NewRuns(store RunStore, root int64, logger *slog.Logger) *Runs {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Runs{store: store, root: root, logger: logger, queue: make(chan Finished, runQueueSize), done: make(chan struct{}), ctx: ctx, cancel: cancel}
	go r.write()
	return r
}

// NewRunID mints the opaque id a run is recorded under.
func NewRunID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// ValidRunID reports whether id has the shape of a minted run id.
func ValidRunID(id string) bool { return runIDPattern.MatchString(id) }

// Record queues a finished run without ever blocking; a full or closed queue drops it.
func (r *Runs) Record(run Finished) {
	if r == nil {
		return
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		r.droppedShutdown.Add(1)
		return
	}
	select {
	case r.queue <- run:
		r.enqueued.Add(1)
	default:
		r.droppedQueue.Add(1)
		r.logger.Warn("run record dropped", "reason", "queue_full", "dropped", r.droppedQueue.Load())
	}
}

// Stats reports the recorder's counters.
func (r *Runs) Stats() RunStats {
	return RunStats{Enqueued: r.enqueued.Load(), Written: r.written.Load(), Failed: r.failed.Load(), DroppedQueue: r.droppedQueue.Load(), DroppedShutdown: r.droppedShutdown.Load()}
}

// Close stops accepting runs and writes what is queued until ctx ends, then drops the rest.
func (r *Runs) Close(ctx context.Context) {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.queue)
	}
	r.mu.Unlock()
	select {
	case <-r.done:
	case <-ctx.Done():
		r.stop.Store(true)
		r.cancel()
		<-r.done
	}
}

func (r *Runs) write() {
	defer close(r.done)
	for run := range r.queue {
		if r.stop.Load() {
			r.droppedShutdown.Add(1)
			continue
		}
		ctx, cancel := context.WithTimeout(r.ctx, runWriteBound)
		err := r.file(ctx, run)
		cancel()
		if err != nil {
			r.failed.Add(1)
			r.logger.Warn("run record not written", "run", run.RunID, "error", err)
			continue
		}
		r.written.Add(1)
	}
}

func (r *Runs) file(ctx context.Context, run Finished) error {
	record := buildRecord(run)
	content, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return r.store.WriteProcessRun(ctx, RunWrite{Root: r.root, Name: runName(record.RunID), Status: record.Status, Content: content, Process: record.Process.ID})
}

func buildRecord(run Finished) RunRecord {
	record := RunRecord{RunID: run.RunID, Process: run.Response.Process, Via: run.Via, StartedAt: run.Started.UTC().Format(time.RFC3339Nano), ElapsedMS: run.Elapsed.Milliseconds(), Status: run.Response.Status, Error: run.Response.Error, Trace: run.Response.Trace}
	record.Arguments, record.ArgumentsTruncated = bound(run.Request.Arguments)
	if len(run.Response.Output) > 0 {
		record.Output, record.OutputTruncated = bound(run.Response.Output)
	}
	return record
}

func bound(value any) (any, bool) {
	encoded, err := json.Marshal(value)
	if err != nil || len(encoded) <= RunBoundBytes {
		return value, false
	}
	cut := RunBoundBytes
	for cut > 0 && !utf8.Valid(encoded[:cut]) {
		cut--
	}
	return string(encoded[:cut]), true
}

func runName(id string) string { return runNamePrefix + id }

// List returns one page of run summaries, newest first.
func (r *Runs) List(ctx context.Context, filter RunFilter) (RunList, error) {
	page, err := r.store.ListProcessRuns(ctx, RunQuery{Root: r.root, Status: filter.Status, Process: filter.Process, From: filter.From, To: filter.To, Count: filter.Count, Continue: filter.Continue})
	if err != nil {
		return RunList{}, ErrGraphUnavailable
	}
	list := RunList{Runs: make([]RunSummary, 0, len(page.Rows)), Continue: page.Continue, Recording: r.Stats()}
	for _, row := range page.Rows {
		record, ok := decodeRecord(row)
		if !ok {
			continue
		}
		summary := RunSummary{RunID: record.RunID, Process: record.Process, Via: record.Via, StartedAt: record.StartedAt, ElapsedMS: record.ElapsedMS, Status: record.Status}
		if record.Error != nil {
			summary.ErrorCode = record.Error.Code
		}
		list.Runs = append(list.Runs, summary)
	}
	return list, nil
}

// Get returns the record of one run, or ErrRunNotFound when no record carries id.
func (r *Runs) Get(ctx context.Context, id string) (RunRecord, error) {
	if !ValidRunID(id) {
		return RunRecord{}, ErrRunNotFound
	}
	page, err := r.store.ListProcessRuns(ctx, RunQuery{Root: r.root, Name: runName(id), Count: 2})
	if err != nil {
		return RunRecord{}, ErrGraphUnavailable
	}
	for _, row := range page.Rows {
		if row.Name != runName(id) {
			continue
		}
		if record, ok := decodeRecord(row); ok {
			return record, nil
		}
	}
	return RunRecord{}, ErrRunNotFound
}

func decodeRecord(row RunRow) (RunRecord, bool) {
	d := json.NewDecoder(strings.NewReader(row.Content))
	d.UseNumber()
	var record RunRecord
	if d.Decode(&record) != nil || record.RunID == "" {
		return RunRecord{}, false
	}
	record.Status = row.Status
	if record.Status == "" {
		record.Status = StatusUnknown
	}
	return record, true
}
