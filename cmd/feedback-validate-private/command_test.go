package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
	"strings"
	"testing"
)

type fakeReadClient struct {
	ramGraph
	reads int
}

func (g *fakeReadClient) Node(_ context.Context, id int64, _ loop.Filter) (loop.Anchor, bool, error) {
	g.reads++
	if id == 7 {
		return loop.Anchor{ID: 7, Type: "memory-root", Name: "Feedback memory (mamgo)", Content: "root"}, true, nil
	}
	return loop.Anchor{ID: 8, Type: "process", Content: "process"}, true, nil
}
func (g *fakeReadClient) ListGraph(_ context.Context, _ process.GraphReadScope, q process.GraphListQuery) (process.GraphListResult, error) {
	g.reads++
	if q.Type == "location-reference" {
		return process.GraphListResult{Nodes: []process.GraphListNode{{ID: 1, Type: q.Type, Name: "Location reference", Content: `{"referenceVersion":"public","areas":[],"stateAliases":{}}`}}, Count: 1}, nil
	}
	return process.GraphListResult{Nodes: []process.GraphListNode{}, Count: 0}, nil
}
func testArgs(t *testing.T) []string {
	t.Helper()
	s, e := compiledSource()
	if e != nil {
		t.Fatal(e)
	}
	return []string{"--phase", "before-customer", "--customer-ordinal", "1", "--memory-root-id", "7", "--process-id", "8", "--memory-root-sha256", process.Hash("root"), "--process-sha256", process.Hash("process"), "--code-sha256", process.Hash(s), "--deadline", "1m"}
}
func TestGuardBeforeInputOrConfig(t *testing.T) {
	// Both cases use otherwise valid options and input. The positive control
	// proves that a removed guard cannot hide behind an unrelated refusal.
	args := testArgs(t)
	for _, protected := range []bool{false, true} {
		name := "failed_protection"
		if protected {
			name = "successful_protection_control"
		}
		t.Run(name, func(t *testing.T) {
			input := bytes.NewBufferString(`{"version":1,"customerId":1}`)
			originalBytes := input.Len()
			var output bytes.Buffer
			guardCalls, dialCalls := 0, 0
			g := &fakeReadClient{}
			exit := command(args, input, &output, func() error {
				guardCalls++
				if !protected {
					return errors.New("synthetic private guard sentinel")
				}
				return nil
			}, func() (readClient, error) {
				dialCalls++
				return g, nil
			})
			if !protected {
				const failure = "{\"complete\":false,\"hold\":true,\"failure\":\"dump_protection_unavailable\"}\n"
				if guardCalls != 1 || dialCalls != 0 || input.Len() != originalBytes || g.reads != 0 || exit != 1 || output.String() != failure {
					t.Fatalf("guard boundary: guardCalls=%d dialCalls=%d consumed=%d graphReads=%d exit=%d safeReceipt=%t", guardCalls, dialCalls, originalBytes-input.Len(), g.reads, exit, output.String() == failure)
				}
			} else if guardCalls != 1 || dialCalls != 1 || input.Len() != 0 || g.reads != 9 || exit != 0 || !strings.Contains(output.String(), `"complete":true`) {
				t.Fatalf("valid consumer control: guardCalls=%d dialCalls=%d consumed=%d graphReads=%d exit=%d", guardCalls, dialCalls, originalBytes-input.Len(), g.reads, exit)
			}
			if strings.Contains(output.String(), "sentinel") {
				t.Fatal("guard diagnostic leaked")
			}
		})
	}
}
func TestStrictInputAndSentinels(t *testing.T) {
	args := testArgs(t)
	for _, input := range []string{`{"version":1,"customerId":1,"sentinel":"PRIVATE"}`, `{"version":1,"customerId":1,"customerId":2}`, `{"version":1,"customerId":1,"snapshot":null}`, `{"version":1,"customerId":1} {}`, `{"version":1,"customerId":"PRIVATE"}`} {
		var output bytes.Buffer
		dialed := false
		code := command(args, strings.NewReader(input), &output, func() error { return nil }, func() (readClient, error) { dialed = true; return nil, errors.New("PRIVATE") })
		if code != 1 || dialed || strings.Contains(output.String(), "PRIVATE") {
			t.Fatal("strict input admitted")
		}
	}
}
func TestInputByteBoundAndNativeCheckpoint(t *testing.T) {
	args := testArgs(t)
	input := `{"version":1,"customerId":1}`
	input += strings.Repeat(" ", (1<<20)-len(input))
	for _, extra := range []bool{false, true} {
		body := input
		if extra {
			body += " "
		}
		var output bytes.Buffer
		g := &fakeReadClient{}
		dialed := false
		code := command(args, strings.NewReader(body), &output, func() error { return nil }, func() (readClient, error) { dialed = true; return g, nil })
		if extra {
			if code != 1 || dialed {
				t.Fatal("oversized input admitted")
			}
		} else if code != 0 || !dialed || g.reads != 9 || !strings.Contains(output.String(), `"complete":true`) {
			t.Fatal("at-bound checkpoint rejected")
		}
	}
}
func TestSummaryNoPrivateStrings(t *testing.T) {
	for _, raw := range []string{`{"summary":{"complete":true,"private":"SECRET"}}`, `{"summary":{"complete":true,"units":{"rating":{"lexicalClass":"SECRET"}}}}`} {
		if _, e := safePhaseSummary([]byte(raw), options{phase: "before-ingest"}, nil, 0); e == nil {
			t.Fatal("private summary accepted")
		}
	}
}
