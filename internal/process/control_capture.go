package process

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/telmengedar/processor/internal/completion"
)

const controlModel = "qwen4:35b-a3b-q4_K_M"
const controlPinsHash = "d8608882ace58cd08cb62f8a32db571c0b9ca257cefc498395b92f11cdc51b8a"
const controlByteLimit = 256 << 10
const controlStatusBytes = 512
const controlMarkerBytes = 6

type controlManifest struct {
	Version         int       `json:"version"`
	ArmingID        string    `json:"armingId"`
	ArmedAt         time.Time `json:"armedAt"`
	ExpiresAt       time.Time `json:"expiresAt"`
	OutputDirectory string    `json:"outputDirectory"`
	StateDirectory  string    `json:"stateDirectory"`
	PinsSHA256      string    `json:"pinsSha256"`
}

type controlPins struct {
	Root              Member           `json:"root"`
	Steps             []Member         `json:"steps"`
	Templates         []Member         `json:"templates"`
	StageTools        []int64          `json:"stageTools"`
	ParticipationTool Member           `json:"participationTool"`
	AssessmentTool    Member           `json:"assessmentTool"`
	Dependency        Member           `json:"dependency"`
	Edges             []controlEdgePin `json:"edges"`
}

type controlEdgePin struct {
	Source int64  `json:"source"`
	Target int64  `json:"target"`
	SHA256 string `json:"sha256"`
}

//go:embed artifacts/control-capture-profile.json
var controlProfile string

func approvedControlPins() controlPins {
	var pins controlPins
	_ = decode(controlProfile, &pins)
	return pins
}

// ControlCapture retains only pinned, finite control metadata in a bounded private sink.
type ControlCapture struct {
	mu                        sync.Mutex
	pins                      controlPins
	armingID                  string
	expiresAt                 time.Time
	deadline                  time.Time
	queue                     chan controlRecord
	stop                      chan struct{}
	done                      chan struct{}
	once                      sync.Once
	disabled                  atomic.Bool
	dropped                   atomic.Uint64
	reason                    atomic.Uint32
	runs, records, bytes      int
	events, status, directory *os.File
}

type controlSession struct {
	collector *ControlCapture
	id        string
	root      Member
}
type controlEvent struct {
	record              controlRecord
	participationToolID int64
}

type controlPredicate struct {
	Target      int64  `json:"target"`
	ContextHash string `json:"contextHash"`
	OperandType string `json:"operandType"`
	Present     bool   `json:"present"`
	Matched     bool   `json:"matched"`
}

type controlRecord struct {
	CaptureID            string              `json:"captureId"`
	UTC                  time.Time           `json:"utc"`
	Root                 Member              `json:"root"`
	Step                 Member              `json:"step"`
	Template             Member              `json:"template"`
	Ordinal              int                 `json:"ordinal"`
	Attempt              int                 `json:"attempt"`
	ModelSource          string              `json:"modelSource"`
	Thinking             string              `json:"thinking"`
	Finish               string              `json:"finish"`
	ProviderError        bool                `json:"providerError"`
	ToolCount            int                 `json:"toolCount"`
	ReplyBytes           int                 `json:"replyBytes"`
	ReplyPresent         bool                `json:"replyPresent"`
	ExactReply           bool                `json:"exactReply"`
	ExactSilence         bool                `json:"exactSilence"`
	TrimControl          bool                `json:"trimControl"`
	CaseControl          bool                `json:"caseControl"`
	QuoteControl         bool                `json:"quoteControl"`
	PunctuationControl   bool                `json:"punctuationControl"`
	FenceControl         bool                `json:"fenceControl"`
	ClassifierBound      bool                `json:"classifierBound"`
	OfferedTool          bool                `json:"offeredTool"`
	ParticipationTool    bool                `json:"participationTool"`
	ArgumentReplyType    string              `json:"argumentReplyType"`
	AcceptedReplyBoolean *bool               `json:"acceptedReplyBoolean"`
	AssessmentTool       bool                `json:"assessmentTool"`
	ArgumentsType        string              `json:"argumentsType"`
	FactsType            string              `json:"factsType"`
	MoveType             string              `json:"moveType"`
	ExtraArguments       *int                `json:"extraArguments"`
	Schema               string              `json:"schema"`
	NativeKind           string              `json:"nativeKind"`
	NativeError          string              `json:"nativeError"`
	NativeReplyType      string              `json:"nativeReplyType"`
	NativeKindType       string              `json:"nativeKindType"`
	Predicates           [3]controlPredicate `json:"predicates"`
	PredicateCount       int                 `json:"predicateCount"`
	MatchingCount        int                 `json:"matchingCount"`
	DefaultPresent       bool                `json:"defaultPresent"`
	SelectedTarget       int64               `json:"selectedTarget"`
	Routing              string              `json:"routing"`
	Exports              string              `json:"exports"`
	ExportFactsType      string              `json:"exportFactsType"`
	ExportMoveType       string              `json:"exportMoveType"`
}

// OpenControlCapture fails capture closed without changing service startup or inference.
func OpenControlCapture(path string) (*ControlCapture, string) {
	if path == "" {
		return nil, "unset"
	}
	raw, err := readControlManifest(path)
	if err != nil {
		return nil, "manifest_refused"
	}
	var m controlManifest
	now := time.Now()
	if len(raw) > 8192 || decode(string(raw), &m) != nil || (m.Version != 1 && m.Version != 2) || m.PinsSHA256 != controlPinsHash || m.StateDirectory != controlStateDirectory || len(m.ArmingID) != 32 || m.ArmingID != strings.ToLower(m.ArmingID) {
		return nil, "manifest_refused"
	}
	if _, err = hex.DecodeString(m.ArmingID); err != nil {
		return nil, "manifest_refused"
	}
	deadline, valid := controlDeadline(m, now)
	if !valid {
		return nil, "expired_or_invalid"
	}
	events, status, dir, err := openControlSink(m)
	if err != nil {
		return nil, "sink_refused"
	}
	c := &ControlCapture{pins: approvedControlPins(), armingID: m.ArmingID, expiresAt: m.ExpiresAt, deadline: deadline, queue: make(chan controlRecord, 8), stop: make(chan struct{}), done: make(chan struct{}), bytes: controlStatusBytes + controlMarkerBytes, events: events, status: status, directory: dir}
	go c.write()
	return c, "enabled"
}

func controlDeadline(m controlManifest, now time.Time) (time.Time, bool) {
	var limit time.Duration
	switch m.Version {
	case 1:
		limit = 30 * time.Minute
	case 2:
		limit = 2 * time.Hour
	default:
		return time.Time{}, false
	}
	if m.ArmedAt.After(now) || !m.ExpiresAt.After(now) || !m.ExpiresAt.After(m.ArmedAt) || m.ExpiresAt.Sub(m.ArmedAt) > limit {
		return time.Time{}, false
	}
	return now.Add(m.ExpiresAt.Sub(now)), true
}

func (c *ControlCapture) halt(reason uint32) {
	if c == nil {
		return
	}
	c.reason.CompareAndSwap(0, reason)
	c.disabled.Store(true)
	c.once.Do(func() { close(c.stop) })
}

// Close disables collection and waits only for the private writer to finish.
func (c *ControlCapture) Close() {
	if c == nil {
		return
	}
	c.halt(1)
	<-c.done
}

func (c *ControlCapture) begin(s *Snapshot) *controlSession {
	if c == nil || c.disabled.Load() {
		return nil
	}
	if time.Now().After(c.deadline) {
		c.halt(2)
		return nil
	}
	if !c.matches(s) {
		return nil
	}
	if !c.mu.TryLock() {
		c.dropped.Add(1)
		return nil
	}
	defer c.mu.Unlock()
	if c.disabled.Load() {
		return nil
	}
	if c.runs >= 10 {
		c.halt(3)
		return nil
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		c.halt(6)
		return nil
	}
	c.runs++
	return &controlSession{c, hex.EncodeToString(id[:]), c.pins.Root}
}

func (c *ControlCapture) matches(s *Snapshot) bool {
	p := c.pins
	if s.ID != p.Root.ID || s.Hash != p.Root.SHA256 || s.Hashes[p.AssessmentTool.ID] != p.AssessmentTool.SHA256 {
		return false
	}
	if p.ParticipationTool.ID != 0 && s.Hashes[p.ParticipationTool.ID] != p.ParticipationTool.SHA256 {
		return false
	}
	if p.Dependency.ID != 0 && s.Hashes[p.Dependency.ID] != p.Dependency.SHA256 {
		return false
	}
	for i, pin := range p.Steps {
		step, ok := s.Steps[pin.ID]
		if !ok || step.Kind != "judgement" || step.codeID != 0 || s.Hashes[pin.ID] != pin.SHA256 || step.templateID != p.Templates[i].ID || s.Hashes[step.templateID] != p.Templates[i].SHA256 {
			return false
		}
		tool := p.StageTools[i]
		if tool == 0 && len(step.Tools) != 0 || tool != 0 && (len(step.Tools) != 1 || step.Tools[0] != tool) {
			return false
		}
		promptRef, toolRef := 0, 0
		for _, ref := range s.References {
			if ref.Target == pin.ID {
				if ref.Source == step.templateID && ref.LinkType == "Unidirectional" && Hash(ref.Context) == "673da399f96492bbdad08908a976bb45f5b63b984ad23a2225a1da08dd639290" {
					promptRef++
				} else if tool != 0 && ref.Source == tool && ref.LinkType == "Unidirectional" && Hash(ref.Context) == "a903fedb17301ec38a0f55628ad5bbe7f7f00d210b2ad8b3c916706571c32a14" {
					toolRef++
				} else {
					return false
				}
			}
		}
		if promptRef != 1 || tool != 0 && toolRef != 1 {
			return false
		}
		want := 0
		for _, ep := range p.Edges {
			if ep.Source == pin.ID {
				want++
			}
		}
		if len(s.Edges[pin.ID]) != want {
			return false
		}
		for _, edge := range s.Edges[pin.ID] {
			matched := false
			for _, ep := range p.Edges {
				if ep.Source == edge.Source && ep.Target == edge.Target && ep.SHA256 == Hash(edge.Context) && edge.LinkType == "Unidirectional" {
					matched = true
				}
			}
			if !matched {
				return false
			}
		}
	}
	return true
}

func (s *controlSession) observe(snapshot *Snapshot, step Step, trace Trace, attempt int, call completion.Request, result completion.Result, callErr error) *controlEvent {
	if s == nil || s.collector.disabled.Load() || trace.Model != controlModel {
		return nil
	}
	found := false
	for _, p := range s.collector.pins.Steps {
		if p.ID == trace.StepID {
			found = true
		}
	}
	if !found {
		return nil
	}
	r := controlRecord{CaptureID: s.id, UTC: time.Now().UTC(), Root: s.root, Step: Member{trace.StepID, trace.Hash}, Template: Member{step.templateID, snapshot.Hashes[step.templateID]}, Ordinal: trace.Ordinal, Attempt: attempt, ModelSource: controlEnum(trace.ModelSource, "step", "run", "configured"), Thinking: controlThinking(call.Thinking), Finish: controlEnum(result.FinishReason, "stop", "length", "tool_calls"), ProviderError: callErr != nil, ToolCount: controlCount(len(result.Calls)), ReplyBytes: controlCount(len(result.Text)), ReplyPresent: result.Text != "", Schema: "not_applicable", NativeKind: "absent", NativeError: "none", NativeReplyType: "absent", NativeKindType: "absent", ArgumentsType: "absent", ArgumentReplyType: "absent", FactsType: "absent", MoveType: "absent", Routing: "not_reached", Exports: "not_reached", ExportFactsType: "absent", ExportMoveType: "absent"}
	r.ExactReply = result.Text == "REPLY"
	r.ExactSilence = result.Text == "SILENCE"
	if len(result.Text) <= 4096 {
		v := strings.TrimSpace(result.Text)
		r.TrimControl = controlToken(v)
		r.CaseControl = controlToken(strings.ToUpper(v))
		r.QuoteControl = controlToken(strings.Trim(v, "\"'`"))
		r.PunctuationControl = controlToken(strings.TrimRight(v, ".!?;:"))
		r.FenceControl = strings.HasPrefix(v, "```") && strings.HasSuffix(v, "```") && controlToken(strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(v, "```"), "```")))
	} else {
		r.ClassifierBound = true
	}
	if len(result.Calls) == 1 {
		selected := result.Calls[0]
		for _, id := range step.Tools {
			if snapshot.Tools[id].Name == selected.Name {
				r.OfferedTool = true
				r.AssessmentTool = id == s.collector.pins.AssessmentTool.ID
				r.ParticipationTool = id == s.collector.pins.ParticipationTool.ID
			}
		}
		if len(selected.Arguments) <= MaxDefinitionBytes {
			var args any
			if decode(string(selected.Arguments), &args) == nil {
				r.ArgumentsType = controlType(args)
				if object, ok := args.(map[string]any); ok {
					r.FactsType = controlMemberType(object, "factsBrief")
					r.MoveType = controlMemberType(object, "nextMoveText")
					r.ArgumentReplyType = controlMemberType(object, "reply")
					if r.ParticipationTool || r.AssessmentTool {
						extra := 0
						for key := range object {
							if r.ParticipationTool && key != "reply" || r.AssessmentTool && key != "factsBrief" && key != "nextMoveText" {
								extra++
							}
						}
						r.ExtraArguments = &extra
					}
				}
			} else {
				r.ArgumentsType = "invalid_json"
			}
		} else {
			r.ArgumentsType = "bound"
		}
		r.Schema = "unknown"
	}
	return &controlEvent{record: r, participationToolID: s.collector.pins.ParticipationTool.ID}
}

func (e *controlEvent) converted(value any, selected *selectedCall, err error) {
	r := &e.record
	r.NativeError = controlError(err)
	if object, ok := value.(map[string]any); ok {
		r.NativeReplyType = controlMemberType(object, "reply")
		r.NativeKindType = controlMemberType(object, "kind")
		if kind, ok := object["kind"].(string); ok {
			r.NativeKind = controlEnum(kind, "reply", "tool")
		}
	}
	if selected != nil {
		r.Schema = "pass"
		if err == nil && r.ParticipationTool && selected.ToolID == e.participationToolID {
			if accepted, ok := selected.Arguments["reply"].(bool); ok {
				r.AcceptedReplyBoolean = &accepted
			}
		}
	} else if r.NativeError == "tool_input" {
		r.Schema = "fail"
	}
}

func (e *controlEvent) predicate(edge Edge, operand any, err error, matched bool) {
	r := &e.record
	if r.PredicateCount >= len(r.Predicates) {
		return
	}
	r.Predicates[r.PredicateCount] = controlPredicate{Target: edge.Target, ContextHash: Hash(edge.Context), OperandType: controlType(operand), Present: err == nil, Matched: matched}
	if err != nil {
		r.Predicates[r.PredicateCount].OperandType = "absent"
	}
	r.PredicateCount++
	if matched {
		r.MatchingCount++
	}
}

func (e *controlEvent) routed(edge Edge, err error) {
	e.record.Routing = controlError(err)
	e.record.SelectedTarget = edge.Target
}

func (e *controlEvent) exports(value any, err error) {
	e.record.Exports = "applied"
	if err != nil {
		e.record.Exports = "failed"
	}
	object, _ := value.(map[string]any)
	args, _ := object["args"].(map[string]any)
	e.record.ExportFactsType = controlMemberType(args, "factsBrief")
	e.record.ExportMoveType = controlMemberType(args, "nextMoveText")
}

func (c *ControlCapture) emit(r controlRecord) {
	if c.disabled.Load() {
		c.dropped.Add(1)
		return
	}
	if time.Now().After(c.deadline) {
		c.halt(2)
		c.dropped.Add(1)
		return
	}
	if !c.mu.TryLock() {
		c.dropped.Add(1)
		return
	}
	defer c.mu.Unlock()
	if c.disabled.Load() {
		c.dropped.Add(1)
		return
	}
	data, _ := json.Marshal(r)
	if c.records >= 128 || c.bytes+len(data)+1 > controlByteLimit {
		c.dropped.Add(1)
		c.halt(4)
		return
	}
	select {
	case c.queue <- r:
		c.records++
		c.bytes += len(data) + 1
	default:
		c.dropped.Add(1)
		c.halt(5)
	}
}

func (c *ControlCapture) write() {
	defer close(c.done)
	defer c.events.Close()
	defer c.status.Close()
	defer c.directory.Close()
	timer := time.NewTimer(time.Until(c.deadline))
	defer timer.Stop()
	if !c.writeStatus() {
		c.halt(6)
	}
	for {
		select {
		case r := <-c.queue:
			if !c.writeRecord(r) {
				c.halt(6)
			}
		case <-timer.C:
			c.halt(2)
		case <-c.stop:
			for {
				select {
				case r := <-c.queue:
					if !c.writeRecord(r) {
						c.halt(6)
					}
				default:
					c.writeStatus()
					return
				}
			}
		}
	}
}

func (c *ControlCapture) writeRecord(r controlRecord) bool {
	data, err := json.Marshal(r)
	if err != nil {
		return false
	}
	data = append(data, '\n')
	n, err := c.events.Write(data)
	if err != nil || n != len(data) || c.events.Sync() != nil {
		return false
	}
	return c.writeStatus()
}

func (c *ControlCapture) writeStatus() bool {
	c.mu.Lock()
	status := struct {
		Version   int       `json:"version"`
		ArmingID  string    `json:"armingId"`
		ExpiresAt time.Time `json:"expiresAt"`
		Disabled  bool      `json:"disabled"`
		Reason    uint32    `json:"reason"`
		Runs      int       `json:"runs"`
		Records   int       `json:"records"`
		Bytes     int       `json:"reservedBytes"`
		Dropped   uint64    `json:"dropped"`
	}{1, c.armingID, c.expiresAt, c.disabled.Load(), c.reason.Load(), c.runs, c.records, c.bytes, c.dropped.Load()}
	c.mu.Unlock()
	data, _ := json.Marshal(status)
	buffer := make([]byte, controlStatusBytes)
	for i := range buffer {
		buffer[i] = ' '
	}
	copy(buffer, data)
	buffer[len(buffer)-1] = '\n'
	n, err := c.status.WriteAt(buffer, 0)
	return err == nil && n == len(buffer) && c.status.Sync() == nil
}

func controlCount(n int) int {
	if n > 1<<20 {
		return 1 << 20
	}
	return n
}
func controlToken(s string) bool { return s == "REPLY" || s == "SILENCE" }
func controlEnum(s string, allowed ...string) string {
	for _, v := range allowed {
		if s == v {
			return v
		}
	}
	if s == "" {
		return "unknown"
	}
	return "other"
}
func controlThinking(t completion.Thinking) string {
	if t.IsZero() {
		return "omitted"
	}
	if t == completion.BoolThinking(false) {
		return "false"
	}
	if t == completion.BoolThinking(true) {
		return "true"
	}
	for _, name := range []string{"low", "medium", "high", "xhigh"} {
		if t == completion.NamedThinking(name) {
			return name
		}
	}
	return "other"
}
func controlType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number, float64, int, int64:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return "opaque"
	}
}
func controlMemberType(object map[string]any, key string) string {
	v, ok := object[key]
	if !ok {
		return "absent"
	}
	return controlType(v)
}
func controlError(err error) string {
	if err == nil {
		return "none"
	}
	var failure *Error
	if errors.As(err, &failure) {
		return controlEnum(failure.Code, "model_unavailable", "process_cancelled", "no_answer", "tool_input", "tool_not_allowed", "invalid_decision", "invalid_transition", "invalid_binding", "context_bound")
	}
	return "other"
}
