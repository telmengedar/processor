package process

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var withheldExplanations = map[string]string{
	"missing_capability": "The ability to do this is missing, so there is no answer.",
	"needs_authority":    "Doing this needs an authority that has not been granted, so there is no answer.",
	"needs_input":        "More input is needed before this can be answered.",
	"failed":             "The task failed, so there is no confirmed result.",
}

type CallerInput struct {
	InputID   string    `json:"inputId"`
	Question  string    `json:"question"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type CallerAnswer struct {
	InputID string `json:"inputId"`
	Answer  string `json:"answer"`
}

type TaskEvent struct {
	TaskResponse
	TaskID   string           `json:"taskId"`
	Input    *CallerInput     `json:"input,omitempty"`
	Approval *ApprovalRequest `json:"approval,omitempty"`
}

type TaskController struct {
	mu       sync.Mutex
	operator *Operator
	service  context.Context
	task     *callerTask
	duration time.Duration
}

type callerTask struct {
	mu             sync.Mutex
	id             string
	ctx            context.Context
	cancel         context.CancelFunc
	deadline       time.Time
	started        time.Time
	event          TaskEvent
	changed        chan struct{}
	answers        chan string
	clarifications map[string]any
	done           bool
	stopCode       string
	grounded       bool
	approval       *ApprovalRequest
	decided        chan struct{}
	verdict        string
}

func NewTaskController(ctx context.Context, o *Operator) *TaskController {
	return &TaskController{operator: o, service: ctx, duration: 10 * time.Minute}
}

func (c *TaskController) Start(ctx context.Context, request TaskRequest) (TaskEvent, error) {
	task, err := c.admit(request)
	if err != nil {
		return TaskEvent{}, err
	}
	return task.wait(ctx)
}

// StartDetached admits a task like Start and returns its state without waiting for it.
func (c *TaskController) StartDetached(request TaskRequest) (TaskEvent, error) {
	task, err := c.admit(request)
	if err != nil {
		return TaskEvent{}, err
	}
	return task.current(), nil
}

func (c *TaskController) admit(request TaskRequest) (*callerTask, error) {
	if c == nil || c.operator == nil || !c.operator.CallerEnabled() {
		return nil, failure("caller_unavailable", "caller continuation is not configured")
	}
	if request.Parameters == nil {
		request.Parameters = map[string]any{}
	}
	raw, err := json.Marshal(request)
	if err != nil || len(raw) > 8192 || len(request.Task) > 4096 || !utf8.ValidString(request.Task) || strings.TrimSpace(request.Task) == "" {
		return nil, failure("invalid_request", "invalid task contract")
	}
	var owned TaskRequest
	if decode(string(raw), &owned) != nil {
		return nil, failure("invalid_request", "invalid task contract")
	}
	c.mu.Lock()
	if c.task != nil {
		c.task.mu.Lock()
		active := !c.task.done
		c.task.mu.Unlock()
		if active {
			c.mu.Unlock()
			return nil, failure("task_busy", "another logical task is active")
		}
	}
	if c.service.Err() != nil {
		c.mu.Unlock()
		return nil, failure("continuation_unavailable", "service is stopping")
	}
	deadline := time.Now().Add(c.duration)
	worker, cancel := context.WithDeadline(c.service, deadline)
	if actual, ok := worker.Deadline(); ok {
		deadline = actual
	}
	task := &callerTask{id: rand.Text(), ctx: worker, cancel: cancel, deadline: deadline, started: time.Now(), changed: make(chan struct{}), answers: make(chan string, 1), clarifications: map[string]any{"turns": []any{}}, grounded: c.operator.grounded}
	task.event = TaskEvent{TaskResponse: TaskResponse{Outcome: "running", Model: c.operator.Profile.Model, Thinking: c.operator.Profile.Thinking}, TaskID: task.id}
	c.task = task
	c.mu.Unlock()
	go func() {
		result := c.operator.run(worker, owned, task)
		task.mu.Lock()
		if code := task.contextCodeLocked(); code != "" {
			result.Outcome = "failed"
			result.Error = failure(code, "caller task stopped")
			result.Feedback = ""
			if result.Outbound != nil {
				result.Explanation = ""
			}
		}
		task.event = TaskEvent{TaskResponse: result, TaskID: task.id}
		task.done = true
		task.clarifications = nil
		task.answers = nil
		task.publishLocked()
		task.mu.Unlock()
		cancel()
	}()
	return task, nil
}

// Wait blocks until no task is running, its receipt write included, or until ctx ends.
func (c *TaskController) Wait(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	task := c.task
	c.mu.Unlock()
	if task == nil {
		return nil
	}
	for {
		task.mu.Lock()
		done, changed := task.done, task.changed
		task.mu.Unlock()
		if done {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *TaskController) lookup(id string) (*callerTask, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.task == nil || id == "" || c.task.id != id {
		return nil, failure("continuation_unavailable", "logical task is unavailable")
	}
	return c.task, nil
}

func (c *TaskController) Get(id string) (TaskEvent, error) {
	t, err := c.lookup(id)
	if err != nil {
		return TaskEvent{}, err
	}
	return t.current(), nil
}

func (c *TaskController) Input(ctx context.Context, id string, input CallerAnswer) (TaskEvent, error) {
	if input.InputID == "" || !utf8.ValidString(input.Answer) || strings.TrimSpace(input.Answer) == "" || len(input.Answer) > 4096 {
		return TaskEvent{}, failure("invalid_request", "answer must be nonblank UTF-8 within4096bytes")
	}
	t, err := c.lookup(id)
	if err != nil {
		return TaskEvent{}, err
	}
	t.mu.Lock()
	t.expireLocked()
	if t.stopCode == "task_expired" || t.event.Error != nil && t.event.Error.Code == "task_expired" {
		event := t.snapshotLocked()
		t.mu.Unlock()
		return event, failure("task_expired", "logical task expired")
	}
	if t.done || t.ctx.Err() != nil || t.event.Input == nil || t.event.Input.InputID != input.InputID {
		t.mu.Unlock()
		return TaskEvent{}, failure("input_consumed", "input challenge is unavailable")
	}
	turns := t.clarifications["turns"].([]any)
	next := append(append([]any{}, turns...), map[string]any{"question": t.event.Input.Question, "answer": input.Answer})
	raw, _ := json.Marshal(map[string]any{"turns": next})
	if len(raw) > 8192 {
		t.mu.Unlock()
		return TaskEvent{}, failure("invalid_request", "clarification log exceeds8192bytes")
	}
	t.clarifications["turns"] = next
	t.event.Input = nil
	t.event.Outcome = "running"
	t.answers <- input.Answer
	t.publishLocked()
	t.mu.Unlock()
	return t.wait(ctx)
}

func (c *TaskController) Cancel(id string) (TaskEvent, error) {
	t, err := c.lookup(id)
	if err != nil {
		return TaskEvent{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.expireLocked()
	if !t.done && t.stopCode == "" {
		t.stopCode = "caller_cancelled"
		t.closeRequestsLocked()
		t.event.Outcome = "failed"
		t.event.Error = failure(t.stopCode, "caller cancelled logical task")
		t.cancel()
		t.publishLocked()
	}
	return t.snapshotLocked(), nil
}

func (t *callerTask) closeRequestsLocked() {
	t.event.Input, t.event.Approval = nil, nil
	if state := t.event.Outbound; state != nil && state.State == outboundAwaitingApproval {
		closed := *state
		closed.State = outboundTestPassed
		t.event.Outbound = &closed
	}
}

func (t *callerTask) reportOutbound(state OutboundState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.event.Outbound = &state
	t.publishLocked()
}

func (t *callerTask) publishLocked() { close(t.changed); t.changed = make(chan struct{}) }
func (t *callerTask) contextCodeLocked() string {
	if t.stopCode != "" {
		return t.stopCode
	}
	if t.ctx.Err() == context.DeadlineExceeded {
		return "task_expired"
	}
	if t.ctx.Err() != nil {
		return "service_stopped"
	}
	return ""
}
func (t *callerTask) expireLocked() {
	if t.done || t.stopCode != "" {
		return
	}
	if !time.Now().Before(t.deadline) {
		t.stopCode = "task_expired"
		t.cancel()
	} else if t.ctx.Err() != nil {
		t.stopCode = t.contextCodeLocked()
	} else {
		return
	}
	t.closeRequestsLocked()
	t.event.Outcome = "failed"
	t.event.Error = failure(t.stopCode, "logical task stopped")
	t.publishLocked()
}
func (t *callerTask) current() TaskEvent {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.expireLocked()
	return t.snapshotLocked()
}
func (t *callerTask) snapshotLocked() TaskEvent {
	raw, _ := json.Marshal(t.event)
	var copy TaskEvent
	_ = decode(string(raw), &copy)
	if t.grounded && copy.Outcome != "answered" {
		copy.Explanation = withheldExplanations[copy.Outcome]
	}
	return copy
}
func (t *callerTask) wait(ctx context.Context) (TaskEvent, error) {
	for {
		t.mu.Lock()
		t.expireLocked()
		event := t.snapshotLocked()
		changed := t.changed
		t.mu.Unlock()
		if event.Outcome != "running" {
			return event, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return event, ctx.Err()
		case <-t.ctx.Done():
		}
	}
}

type callerOrigin struct {
	process   Identity
	generated bool
}

func (t *callerTask) ask(ctx context.Context, question string, usage *TaskUsage, origin ...callerOrigin) (string, error) {
	if !utf8.ValidString(question) || strings.TrimSpace(question) == "" || len(question) > 2048 {
		return "", failure("tool_input", "ask requires a bounded nonblank question")
	}
	t.mu.Lock()
	t.expireLocked()
	if t.ctx.Err() != nil {
		code := t.contextCodeLocked()
		t.mu.Unlock()
		return "", failure(code, "caller task stopped")
	}
	t.event.Process = nil
	t.event.Generated = false
	if len(origin) > 0 {
		identity := origin[0].process
		t.event.Process = &identity
		t.event.Generated = origin[0].generated
	}
	t.event.Outcome = "awaiting_input"
	t.event.Usage = *usage
	t.event.ElapsedMS = time.Since(t.started).Milliseconds()
	t.event.Input = &CallerInput{InputID: rand.Text(), Question: question, ExpiresAt: t.deadline}
	t.publishLocked()
	t.mu.Unlock()
	select {
	case answer := <-t.answers:
		if ctx.Err() != nil {
			t.mu.Lock()
			code := t.contextCodeLocked()
			t.mu.Unlock()
			return "", failure(code, "caller task stopped")
		}
		return answer, nil
	case <-ctx.Done():
		t.mu.Lock()
		code := t.contextCodeLocked()
		t.mu.Unlock()
		return "", failure(code, "caller task stopped")
	}
}
