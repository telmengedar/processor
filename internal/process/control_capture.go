package process

import (
	"crypto/rand"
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
const controlPinsHash = "deababfe578e325d9b154edb2b01f0f10bf4e10ad4768053277d14113d70df5f"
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
	root      Member
	steps     [2]Member
	templates [2]Member
	tool      Member
	edges     [4]controlEdgePin
}

type controlEdgePin struct {
	source, target int64
	hash           string
}

func approvedControlPins() controlPins {
	return controlPins{
		root:      Member{153064, "2216078d245a1651e674a4edfc0315772c0c342313bfb767136a541bb0c8b182"},
		steps:     [2]Member{{153071, "5d47913ea52f208840c37bec012cc6f7e5e78340007f64ee221d8b5f8f7c1a43"}, {153066, "383c18391e54f28435824f4c070afc5eda5baadfa7f49e45ab7d47501fbb894e"}},
		templates: [2]Member{{151125, "44527b726cf37b821b865d53950041f72d8407219f4b3a2fe49a16534f226d42"}, {152813, "466fe99111f970e2f6de82eab715b6ba811abfa6390f85f914b3b640c610dd86"}},
		tool:      Member{151128, "5d4c57f7835fcea9708fbb938ca443a2faa682a51dfcfcb933130f54b77baf54"},
		edges:     [4]controlEdgePin{{153066, 153067, "8941d7b02be76d39d4e92532f79f2b6afcaccea65ba1e6aa1960382861ecf4c7"}, {153071, 153072, "8e855ca7b7885ac247b87a29deb86b71ece84cfa1413fa07cb39b9498879e4a3"}, {153071, 153073, "152492983322404ba70afc4adb0fcdcaece520350f5ad6bfca2e9f73eeccb230"}, {153071, 153074, "d50b0a1cc5dfe460f88849e106820b7defc5ab9fbe6a668f460a82aa590ff29b"}},
	}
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
type controlEvent struct{ record controlRecord }

type controlPredicate struct {
	Target      int64  `json:"target"`
	ContextHash string `json:"contextHash"`
	OperandType string `json:"operandType"`
	Present     bool   `json:"present"`
	Matched     bool   `json:"matched"`
}

type controlRecord struct {
	CaptureID          string              `json:"captureId"`
	UTC                time.Time           `json:"utc"`
	Root               Member              `json:"root"`
	Step               Member              `json:"step"`
	Template           Member              `json:"template"`
	Ordinal            int                 `json:"ordinal"`
	Attempt            int                 `json:"attempt"`
	ModelSource        string              `json:"modelSource"`
	Thinking           string              `json:"thinking"`
	Finish             string              `json:"finish"`
	ProviderError      bool                `json:"providerError"`
	ToolCount          int                 `json:"toolCount"`
	ReplyBytes         int                 `json:"replyBytes"`
	ReplyPresent       bool                `json:"replyPresent"`
	ExactReply         bool                `json:"exactReply"`
	ExactSilence       bool                `json:"exactSilence"`
	TrimControl        bool                `json:"trimControl"`
	CaseControl        bool                `json:"caseControl"`
	QuoteControl       bool                `json:"quoteControl"`
	PunctuationControl bool                `json:"punctuationControl"`
	FenceControl       bool                `json:"fenceControl"`
	ClassifierBound    bool                `json:"classifierBound"`
	OfferedTool        bool                `json:"offeredTool"`
	AssessmentTool     bool                `json:"assessmentTool"`
	ArgumentsType      string              `json:"argumentsType"`
	FactsType          string              `json:"factsType"`
	MoveType           string              `json:"moveType"`
	ExtraArguments     int                 `json:"extraArguments"`
	Schema             string              `json:"schema"`
	NativeKind         string              `json:"nativeKind"`
	NativeError        string              `json:"nativeError"`
	NativeReplyType    string              `json:"nativeReplyType"`
	NativeKindType     string              `json:"nativeKindType"`
	Predicates         [3]controlPredicate `json:"predicates"`
	PredicateCount     int                 `json:"predicateCount"`
	MatchingCount      int                 `json:"matchingCount"`
	DefaultPresent     bool                `json:"defaultPresent"`
	SelectedTarget     int64               `json:"selectedTarget"`
	Routing            string              `json:"routing"`
	Exports            string              `json:"exports"`
	ExportFactsType    string              `json:"exportFactsType"`
	ExportMoveType     string              `json:"exportMoveType"`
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
	if len(raw) > 8192 || decode(string(raw), &m) != nil || m.Version != 1 || m.PinsSHA256 != controlPinsHash || m.StateDirectory != controlStateDirectory || len(m.ArmingID) != 32 || m.ArmingID != strings.ToLower(m.ArmingID) {
		return nil, "manifest_refused"
	}
	if _, err = hex.DecodeString(m.ArmingID); err != nil {
		return nil, "manifest_refused"
	}
	if m.ArmedAt.After(now) || !m.ExpiresAt.After(now) || !m.ExpiresAt.After(m.ArmedAt) || m.ExpiresAt.Sub(m.ArmedAt) > 30*time.Minute {
		return nil, "expired_or_invalid"
	}
	events, status, dir, err := openControlSink(m)
	if err != nil {
		return nil, "sink_refused"
	}
	c := &ControlCapture{pins: approvedControlPins(), armingID: m.ArmingID, expiresAt: m.ExpiresAt, deadline: now.Add(m.ExpiresAt.Sub(now)), queue: make(chan controlRecord, 8), stop: make(chan struct{}), done: make(chan struct{}), bytes: controlStatusBytes + controlMarkerBytes, events: events, status: status, directory: dir}
	go c.write()
	return c, "enabled"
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
	return &controlSession{c, hex.EncodeToString(id[:]), c.pins.root}
}

func (c *ControlCapture) matches(s *Snapshot) bool {
	p := c.pins
	if s.ID != p.root.ID || s.Hash != p.root.SHA256 || s.Hashes[p.tool.ID] != p.tool.SHA256 {
		return false
	}
	for i, pin := range p.steps {
		step, ok := s.Steps[pin.ID]
		if !ok || step.Kind != "judgement" || step.codeID != 0 || s.Hashes[pin.ID] != pin.SHA256 || step.templateID != p.templates[i].ID || s.Hashes[step.templateID] != p.templates[i].SHA256 {
			return false
		}
		want := 0
		for _, ep := range p.edges {
			if ep.source == pin.ID {
				want++
			}
		}
		if len(s.Edges[pin.ID]) != want {
			return false
		}
		for _, edge := range s.Edges[pin.ID] {
			matched := false
			for _, ep := range p.edges {
				if ep.source == edge.Source && ep.target == edge.Target && ep.hash == Hash(edge.Context) && edge.LinkType == "Unidirectional" {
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
	for _, p := range s.collector.pins.steps {
		if p.ID == trace.StepID {
			found = true
		}
	}
	if !found {
		return nil
	}
	r := controlRecord{CaptureID: s.id, UTC: time.Now().UTC(), Root: s.root, Step: Member{trace.StepID, trace.Hash}, Template: Member{step.templateID, snapshot.Hashes[step.templateID]}, Ordinal: trace.Ordinal, Attempt: attempt, ModelSource: controlEnum(trace.ModelSource, "step", "run", "configured"), Thinking: controlThinking(call.Thinking), Finish: controlEnum(result.FinishReason, "stop", "length", "tool_calls"), ProviderError: callErr != nil, ToolCount: controlCount(len(result.Calls)), ReplyBytes: controlCount(len(result.Text)), ReplyPresent: result.Text != "", Schema: "not_applicable", NativeKind: "absent", NativeError: "none", NativeReplyType: "absent", NativeKindType: "absent", ArgumentsType: "absent", FactsType: "absent", MoveType: "absent", Routing: "not_reached", Exports: "not_reached", ExportFactsType: "absent", ExportMoveType: "absent"}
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
				r.AssessmentTool = id == s.collector.pins.tool.ID
			}
		}
		if len(selected.Arguments) <= MaxDefinitionBytes {
			var args any
			if decode(string(selected.Arguments), &args) == nil {
				r.ArgumentsType = controlType(args)
				if object, ok := args.(map[string]any); ok {
					r.FactsType = controlMemberType(object, "factsBrief")
					r.MoveType = controlMemberType(object, "nextMoveText")
					for key := range object {
						if key != "factsBrief" && key != "nextMoveText" {
							r.ExtraArguments++
						}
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
	return &controlEvent{r}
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
