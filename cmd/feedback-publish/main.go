package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"slices"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

type receipt struct {
	Stage               string                     `json:"stage"`
	Cause               string                     `json:"cause,omitempty"`
	BlueprintSHA256     string                     `json:"blueprintSha256,omitempty"`
	MemoryRoot          process.FeedbackMemoryRoot `json:"memoryRoot"`
	Publication         process.Publication        `json:"publication"`
	DefinitionSHA256    string                     `json:"definitionSha256,omitempty"`
	CreatedNodes        []int64                    `json:"createdNodes"`
	UncertainAllocation bool                       `json:"uncertainAllocation"`
}

type connect func() (process.FeedbackPublisher, error)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, func() (process.FeedbackPublisher, error) {
		cfg, err := boot.LoadGraph()
		if err != nil {
			return nil, err
		}
		return divoid.NewClient(cfg.URL, cfg.Key, nil, nil), nil
	}))
}

func run(args []string, input io.Reader, output, diagnostic io.Writer, dial connect) int {
	return runWithGuard(args, input, output, diagnostic, dial, protectPrivateProcess)
}

func runWithGuard(args []string, input io.Reader, output, diagnostic io.Writer, dial connect, guard func() error) int {
	r := receipt{Stage: "input", CreatedNodes: []int64{}}
	emit := func(cause string) int {
		r.Cause = cause
		if json.NewEncoder(output).Encode(r) != nil {
			return 1
		}
		if cause != "" {
			return 1
		}
		return 0
	}
	if guard() != nil {
		r.Stage = "startup"
		return emit("dump_protection_unavailable")
	}
	f := flag.NewFlagSet("feedback-publish", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	selector := f.String("process", "", "feedback-ingest, insight-consolidation, feedback-guidance, or feedback-setup; empty reads Blueprint stdin")
	mode := f.String("mode", "validate", "validate (offline), check-pin (read-only), or publish (allocates once)")
	id := f.Int64("memory-root", 0, "existing immutable owned memory-root ID")
	hash := f.String("memory-root-sha256", "", "exact lowercase SHA256 of root body")
	expected := f.String("blueprint-sha256", "", "optional canonical Blueprint hash; require match before Graph access")
	timeout := f.Duration("timeout", 2*time.Minute, "validation/Graph context budget after stdin decode; excludes blocking stdin/connector, maximum 10m")
	if f.Parse(args) != nil || f.NArg() != 0 {
		return emit("invalid_flags")
	}
	_ = diagnostic
	if (*mode != "validate" && *mode != "check-pin" && *mode != "publish") || *timeout <= 0 || *timeout > 10*time.Minute || *id <= 0 || !validHash(*hash) {
		return emit("invalid_options")
	}
	r.MemoryRoot = process.FeedbackMemoryRoot{ID: *id, SHA256: *hash}
	var raw []byte
	var err error
	if *selector == "" {
		raw, err = io.ReadAll(io.LimitReader(input, process.MaxDefinitionBytes+1))
	} else {
		var selected process.Blueprint
		switch *selector {
		case "feedback-ingest":
			selected = process.FeedbackIngest()
		case "insight-consolidation":
			selected = process.FeedbackConsolidation()
		case "feedback-guidance":
			selected = process.FeedbackGuidance()
		case "feedback-setup":
			selected = process.FeedbackSetup()
		default:
			return emit("unknown_process")
		}
		raw, err = json.Marshal(selected)
	}
	if err != nil || len(raw) > process.MaxDefinitionBytes {
		return emit("invalid_blueprint")
	}
	var b process.Blueprint
	if !decode(raw, &b) {
		return emit("invalid_blueprint")
	}
	canonical, err := json.Marshal(b)
	if err != nil {
		return emit("invalid_blueprint")
	}
	r.BlueprintSHA256 = process.Hash(string(canonical))
	if *expected != "" && (!validHash(*expected) || *expected != r.BlueprintSHA256) {
		return emit("blueprint_pin_mismatch")
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	if err = process.Validate(ctx, b); err != nil {
		return emit("invalid_definition")
	}
	if !blueprintPin(b, r.MemoryRoot) {
		return emit("blueprint_root_mismatch")
	}
	r.Stage = "validated"
	if *mode == "validate" {
		return emit("")
	}
	g, err := dial()
	if err != nil {
		return emit("graph_configuration_unavailable")
	}
	if err = checkPin(ctx, g, r.MemoryRoot); err != nil {
		return emit("memory_root_read_or_pin_failure")
	}
	r.Stage = "pin_verified"
	if *mode == "check-pin" {
		return emit("")
	}
	r.Stage = "import"
	recorder := &recordingPublisher{FeedbackPublisher: g, bodies: map[int64]string{}}
	r.Publication, err = process.ImportFeedback(ctx, recorder, b, r.MemoryRoot)
	if err != nil {
		var failure *process.FeedbackPublicationFailure
		if errors.As(err, &failure) {
			r.CreatedNodes = append(r.CreatedNodes, failure.CreatedNodes...)
			r.UncertainAllocation = failure.UncertainAllocation
		}
		return emit("import_failed")
	}
	for _, n := range r.Publication.Members {
		if n != *id {
			r.CreatedNodes = append(r.CreatedNodes, n)
		}
	}
	r.CreatedNodes = append(r.CreatedNodes, r.Publication.ProcessID)
	slices.Sort(r.CreatedNodes)
	r.Stage = "readback"
	snapshot, err := process.Load(ctx, g, process.Request{ProcessID: r.Publication.ProcessID})
	if err != nil {
		return emit("definition_readback_failed")
	}
	r.DefinitionSHA256 = snapshot.Hash
	if snapshot.Hash != process.Hash(recorder.bodies[r.Publication.ProcessID]) || snapshot.Name != b.Name {
		return emit("definition_readback_mismatch")
	}
	if err = checkPin(ctx, g, r.MemoryRoot); err != nil {
		return emit("memory_root_readback_failed")
	}
	r.Stage = "published_verified"
	return emit("")
}

func validHash(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}
func decode(raw []byte, v any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func blueprintPin(b process.Blueprint, p process.FeedbackMemoryRoot) bool {
	count := 0
	for _, n := range b.Nodes {
		if n.Symbol == "data_root" {
			body, ok := n.Body.(string)
			if !ok || n.Type != "memory-root" || n.Name != "Feedback memory (mamgo)" || process.Hash(body) != p.SHA256 {
				return false
			}
			count++
		} else if n.Type == "memory-root" {
			return false
		}
	}
	for _, e := range b.Edges {
		if e.From == "data_root" || e.To == "data_root" {
			return false
		}
	}
	return count == 1
}
func checkPin(ctx context.Context, g process.FeedbackPublisher, p process.FeedbackMemoryRoot) error {
	n, ok, err := g.Node(ctx, p.ID, nil)
	if err != nil {
		return err
	}
	if !ok || n.Type != "memory-root" || n.Name != "Feedback memory (mamgo)" || process.Hash(n.Content) != p.SHA256 {
		return errors.New("pin")
	}
	edges, err := g.Links(ctx, p.ID)
	if err != nil {
		return err
	}
	if len(edges) != 0 {
		return errors.New("root edges")
	}
	return nil
}

type recordingPublisher struct {
	process.FeedbackPublisher
	bodies map[int64]string
}

func (p *recordingPublisher) SetProcessContent(ctx context.Context, id int64, body string) error {
	p.bodies[id] = body
	return p.FeedbackPublisher.SetProcessContent(ctx, id, body)
}
