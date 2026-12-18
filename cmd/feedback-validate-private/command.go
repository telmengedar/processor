package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"io"
	"os"
	"time"
)

type options struct {
	phase                                        string
	customerOrdinal, jobOrdinal, snapshotOrdinal int
	root, process                                int64
	rootHash, processHash, sourceHash            string
	deadline                                     time.Duration
}
type privateInput struct {
	Version    int            `json:"version"`
	CustomerID int64          `json:"customerId,omitempty"`
	Snapshot   map[string]any `json:"snapshot,omitempty"`
	Question   map[string]any `json:"question,omitempty"`
	Guidance   *guidanceInput `json:"guidance,omitempty"`
}
type readClient interface {
	process.Graph
	process.GraphLister
}
type connector func() (readClient, error)

func main() {
	os.Exit(command(os.Args[1:], os.Stdin, os.Stdout, protectPrivateProcess, func() (readClient, error) {
		cfg, e := boot.LoadGraph()
		if e != nil {
			return nil, e
		}
		return divoid.NewClient(cfg.URL, cfg.Key, nil, nil), nil
	}))
}
func command(args []string, input io.Reader, output io.Writer, guard func() error, dial connector) int {
	emit := func(code string) int {
		_ = json.NewEncoder(output).Encode(struct {
			Complete bool   `json:"complete"`
			Hold     bool   `json:"hold"`
			Failure  string `json:"failure"`
		}{false, true, code})
		return 1
	}
	if guard() != nil {
		return emit("dump_protection_unavailable")
	}
	o := options{}
	f := flag.NewFlagSet("feedback-validate-private", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&o.phase, "phase", "", "")
	f.IntVar(&o.customerOrdinal, "customer-ordinal", 0, "")
	f.IntVar(&o.jobOrdinal, "job-ordinal", 0, "")
	f.IntVar(&o.snapshotOrdinal, "snapshot-ordinal", 0, "")
	f.Int64Var(&o.root, "memory-root-id", 0, "")
	f.Int64Var(&o.process, "process-id", 0, "")
	f.StringVar(&o.rootHash, "memory-root-sha256", "", "")
	f.StringVar(&o.processHash, "process-sha256", "", "")
	f.StringVar(&o.sourceHash, "code-sha256", "", "")
	f.DurationVar(&o.deadline, "deadline", 0, "")
	if f.Parse(args) != nil || f.NArg() != 0 || !validOptions(o) {
		return emit("invalid_options")
	}
	source, err := compiledSource()
	if err != nil || process.Hash(source) != o.sourceHash {
		return emit("source_pin_mismatch")
	}
	raw, err := io.ReadAll(io.LimitReader(input, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || !uniqueJSON(raw) || !exactPhaseKeys(raw, o.phase) {
		return emit("invalid_input")
	}
	var request privateInput
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	d.DisallowUnknownFields()
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || !phaseInput(o.phase, request) {
		return emit("invalid_input")
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.deadline)
	defer cancel()
	client, err := dial()
	if err != nil {
		return emit("configuration_unavailable")
	}
	for _, pin := range []struct {
		id   int64
		hash string
		kind string
	}{{o.root, o.rootHash, "memory-root"}, {o.process, o.processHash, "process"}} {
		n, found, e := client.Node(ctx, pin.id, loop.Filter{})
		if e != nil || !found || n.Type != pin.kind || process.Hash(n.Content) != pin.hash {
			return emit("pin_mismatch")
		}
		if pin.kind == "memory-root" && n.Name != "Feedback memory (mamgo)" {
			return emit("pin_mismatch")
		}
	}
	// Phase implementations consume only finite compiled queries. No model or
	// process invocation is allowed through the authenticated client interface.
	receipt, err := validatePhase(ctx, client, o, request, source)
	if err != nil {
		return emit("validation_unavailable")
	}
	if json.NewEncoder(output).Encode(receipt) != nil {
		return 1
	}
	return 0
}
func hashValid(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
func validOptions(o options) bool {
	if o.customerOrdinal < 1 || o.customerOrdinal > 3 || o.root <= 0 || o.process <= 0 || !hashValid(o.rootHash) || !hashValid(o.processHash) || !hashValid(o.sourceHash) || o.deadline <= 0 || o.deadline > 10*time.Minute {
		return false
	}
	switch o.phase {
	case "before-customer", "after-customer":
		return o.jobOrdinal == 0 && o.snapshotOrdinal == 0
	case "before-ingest":
		return o.jobOrdinal == 0 && o.snapshotOrdinal >= 1 && o.snapshotOrdinal <= 59
	case "guidance":
		return o.snapshotOrdinal == 0 && o.jobOrdinal >= 1 && o.jobOrdinal <= 43
	}
	return false
}
func phaseInput(phase string, r privateInput) bool {
	if (phase == "guidance" && r.Version != 2) || (phase != "guidance" && r.Version != 1) {
		return false
	}
	switch phase {
	case "before-customer", "after-customer":
		return r.CustomerID > 0 && r.Snapshot == nil && r.Question == nil && r.Guidance == nil
	case "before-ingest":
		return r.CustomerID == 0 && r.Snapshot != nil && r.Question == nil && r.Guidance == nil
	case "guidance":
		return r.CustomerID == 0 && r.Snapshot == nil && r.Question != nil && r.Guidance != nil && r.Guidance.valid()
	}
	return false
}

var errPhase = errors.New("phase_unavailable")
