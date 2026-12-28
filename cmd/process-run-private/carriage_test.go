package main

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/process"
)

func disclosing(t *testing.T, g *fakeGraph, o *options, outputs map[string]process.Declaration, value map[string]any) {
	t.Helper()
	encode := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	step := g.nodes[2]
	step.Content = encode(process.Step{Version: 2, Kind: "return", Key: "end", Output: value})
	g.nodes[2] = step
	var d process.Definition
	if err := json.Unmarshal([]byte(g.nodes[1].Content), &d); err != nil {
		t.Fatal(err)
	}
	d.Outputs = outputs
	for i := range d.Members {
		if d.Members[i].ID == 2 {
			d.Members[i].SHA256 = process.Hash(step.Content)
		}
	}
	n := g.nodes[1]
	n.Content = encode(d)
	g.nodes[1] = n
	o.processHash = process.Hash(n.Content)
}

func marked() map[string]process.Declaration {
	return map[string]process.Declaration{"summary": {Type: "object", Disclose: true}, "reply": {Type: "string"}}
}

func invoke(t *testing.T, args []string, body string) (int, map[string]json.RawMessage, string) {
	t.Helper()
	var out bytes.Buffer
	exit := command(context.Background(), args, strings.NewReader(body), &out)
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &wire); err != nil {
		t.Fatalf("receipt does not parse: %s", out.String())
	}
	return exit, wire, out.String()
}

func clearConfiguration(t *testing.T) {
	t.Helper()
	for _, key := range []string{"PROCESSOR_DIVOID_URL", "PROCESSOR_DIVOID_KEY", "PROCESSOR_MODEL_PROTOCOL", "PROCESSOR_MODEL_URL", "PROCESSOR_MODEL_ID"} {
		t.Setenv(key, "")
	}
}

const snapshotBody = `{"processId":1,"arguments":{"snapshot":"PRIVATE_INPUT_SENTINEL"}}`

func TestCommandCarriesOnlyTheDisclosedOutput(t *testing.T) {
	g, o := fixture(t)
	disclosing(t, g, &o, marked(), map[string]any{"summary": map[string]any{"domain": "public", "available": true, "hold": false}, "reply": "PRIVATE_OUTPUT_SENTINEL"})
	serveGraph(t, g)
	exit, wire, raw := invoke(t, commandArgs(o), snapshotBody)
	if exit != 0 || string(wire["outcome"]) != `"completed"` || string(wire["resultStatus"]) != `"carried"` {
		t.Fatalf("carriage did not complete: exit=%d %s", exit, raw)
	}
	if string(wire["result"]) != `{"available":true,"domain":"public","hold":false}` {
		t.Fatalf("carried value differs: %s", wire["result"])
	}
	if strings.Contains(raw, "PRIVATE") {
		t.Fatal("undisclosed output or input reached stdout")
	}
}

func TestCommandWithoutDisclosureCarriesNothing(t *testing.T) {
	g, o := fixture(t)
	serveGraph(t, g)
	exit, wire, raw := invoke(t, commandArgs(o), snapshotBody)
	if exit != 0 || string(wire["outcome"]) != `"completed"` || string(wire["hold"]) != "false" {
		t.Fatalf("unmarked run did not complete: exit=%d %s", exit, raw)
	}
	if _, present := wire["result"]; present || string(wire["resultStatus"]) != `"none_declared"` {
		t.Fatalf("unmarked definition carried a result: %s", raw)
	}
	if strings.Contains(raw, "PRIVATE") {
		t.Fatal("output reached stdout")
	}
}

func TestCommandCarriesASecondUnrelatedGraph(t *testing.T) {
	g, o := fixture(t)
	disclosing(t, g, &o, map[string]process.Declaration{"verdict": {Type: "object", Disclose: true}}, map[string]any{"verdict": map[string]any{"label": "neutral", "items": []any{1, 2, 3}}})
	var d process.Definition
	json.Unmarshal([]byte(g.nodes[1].Content), &d)
	d.Inputs = map[string]process.Declaration{"number": {Type: "integer"}}
	b, _ := json.Marshal(d)
	n := g.nodes[1]
	n.Name = "Integer calculation"
	n.Content = string(b)
	g.nodes[1] = n
	o.processHash = process.Hash(n.Content)
	serveGraph(t, g)
	exit, wire, raw := invoke(t, commandArgs(o), `{"processId":1,"arguments":{"number":7}}`)
	if exit != 0 || string(wire["resultStatus"]) != `"carried"` || string(wire["result"]) != `{"items":[1,2,3],"label":"neutral"}` {
		t.Fatalf("second graph not carried unchanged: exit=%d %s", exit, raw)
	}
}

func TestCommandRunsUnderAnyDeploymentContextCeiling(t *testing.T) {
	for _, ceiling := range []string{"", "32768", "98304"} {
		t.Run(ceiling, func(t *testing.T) {
			g, o := fixture(t)
			disclosing(t, g, &o, marked(), map[string]any{"summary": map[string]any{"available": true}, "reply": "neutral"})
			serveGraph(t, g)
			if ceiling != "" {
				t.Setenv("PROCESSOR_CONTEXT_BYTES", ceiling)
			}
			exit, wire, raw := invoke(t, commandArgs(o), snapshotBody)
			if exit != 0 || string(wire["outcome"]) != `"completed"` {
				t.Fatalf("run under ceiling %q did not complete: exit=%d %s", ceiling, exit, raw)
			}
		})
	}
}

func TestCommandWithholdsResultWhenHeld(t *testing.T) {
	for _, held := range []string{"apply-unknown", "root-drift", "cancellation"} {
		t.Run(held, func(t *testing.T) {
			g, o := fixture(t)
			disclosing(t, g, &o, marked(), map[string]any{"summary": map[string]any{"marker": "HELD_RESULT_SENTINEL"}, "reply": "neutral"})
			ctx := context.Background()
			switch held {
			case "apply-unknown":
				writing(t, g, &o)
				g.status = "UNKNOWN"
			case "root-drift":
				writing(t, g, &o)
				g.rootDriftAfter = 2
			case "cancellation":
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelled
			}
			r := execute(ctx, o, process.Request{ProcessID: 1, Arguments: map[string]any{"snapshot": "PRIVATE"}}, g, &fakeModel{}, boot.LimitsConfig{})
			if !r.Hold || held == "apply-unknown" && (g.writes != 1 || r.Outcome != "unknown") || held == "root-drift" && r.Outcome != "completed" || held == "cancellation" && r.Outcome != "unknown" {
				t.Fatalf("held scenario not reached: %+v", r)
			}
			b, _ := json.Marshal(r)
			if r.ResultStatus != "withheld" || r.Result != nil || exitCode(r) != 1 || bytes.Contains(b, []byte("HELD_RESULT_SENTINEL")) || bytes.Contains(b, []byte(`"result"`)) {
				t.Fatalf("held run released a result: %s", b)
			}
		})
	}
}

func TestCommandWithholdsResultOnFailedRun(t *testing.T) {
	g, o := fixture(t)
	disclosing(t, g, &o, marked(), map[string]any{"summary": "FAILED_RESULT_SENTINEL", "reply": "neutral"})
	serveGraph(t, g)
	exit, wire, raw := invoke(t, commandArgs(o), snapshotBody)
	if string(wire["outcome"]) != `"failed"` || string(wire["hold"]) != "false" || string(wire["nativeErrorCode"]) != `"invalid_output"` {
		t.Fatalf("definitive failure not reached: %s", raw)
	}
	if _, present := wire["result"]; present || exit != 1 || string(wire["resultStatus"]) != `"withheld"` || strings.Contains(raw, "FAILED_RESULT_SENTINEL") {
		t.Fatalf("failed run released a result: exit=%d %s", exit, raw)
	}
}

func TestCommandRefusesOversizedResult(t *testing.T) {
	g, o := fixture(t)
	disclosing(t, g, &o, marked(), map[string]any{"summary": map[string]any{"text": strings.Repeat("x", 16<<10)}, "reply": "neutral"})
	serveGraph(t, g)
	exit, wire, raw := invoke(t, commandArgs(o), snapshotBody)
	if string(wire["outcome"]) != `"completed"` || string(wire["hold"]) != "false" {
		t.Fatalf("oversized run did not complete: %s", raw)
	}
	if _, present := wire["result"]; present || exit != 1 || string(wire["resultStatus"]) != `"refused"` || strings.Contains(raw, "xxxxxxxx") {
		t.Fatalf("oversized value was not refused whole: exit=%d %s", exit, raw)
	}
}

func TestCommandEchoesInvocationId(t *testing.T) {
	cases := map[string]struct {
		prepare func(*testing.T, *fakeGraph, *options)
		body    string
		code    string
	}{
		"success": {func(t *testing.T, g *fakeGraph, _ *options) { serveGraph(t, g) }, snapshotBody, ""},
		"pin-refusal": {func(t *testing.T, g *fakeGraph, o *options) {
			serveGraph(t, g)
			o.processHash = strings.Repeat("0", 64)
		}, snapshotBody, "pin_refused"},
		"configuration-failure": {func(t *testing.T, _ *fakeGraph, _ *options) { clearConfiguration(t) }, snapshotBody, "invalid_configuration"},
		"invalid-stdin":         {func(t *testing.T, g *fakeGraph, _ *options) { serveGraph(t, g) }, `{}`, "invalid_request"},
		"failed-run": {func(t *testing.T, g *fakeGraph, o *options) {
			disclosing(t, g, o, marked(), map[string]any{"summary": "not an object", "reply": "neutral"})
			serveGraph(t, g)
		}, snapshotBody, "invalid_output"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			g, o := fixture(t)
			c.prepare(t, g, &o)
			_, wire, raw := invoke(t, commandArgs(o), c.body)
			code := ""
			json.Unmarshal(wire["nativeErrorCode"], &code)
			if code != c.code {
				t.Fatalf("scenario not reached: %s", raw)
			}
			if string(wire["invocationId"]) != `"0123456789abcdef0123456789abcdef"` {
				t.Fatalf("invocation not echoed: %s", raw)
			}
		})
	}
}

func TestCommandRejectsMissingOrMalformedInvocationId(t *testing.T) {
	for name, token := range map[string]string{"valid": "0123456789abcdef0123456789abcdef", "absent": "", "short": strings.Repeat("a", 31), "long": strings.Repeat("a", 33), "uppercase": "0123456789ABCDEF0123456789ABCDEF", "non-hex": "0123456789abcdef0123456789abcdeg"} {
		t.Run(name, func(t *testing.T) {
			clearConfiguration(t)
			_, o := fixture(t)
			o.invocation = token
			args := commandArgs(o)
			if token == "" {
				args = args[:len(args)-2]
			}
			exit, wire, raw := invoke(t, args, snapshotBody)
			_, echoed := wire["invocationId"]
			if name == "valid" {
				if string(wire["nativeErrorCode"]) != `"invalid_configuration"` || !echoed {
					t.Fatalf("valid token did not reach configuration: %s", raw)
				}
				return
			}
			if exit != 1 || string(wire["nativeErrorCode"]) != `"invalid_request"` || echoed || string(wire["resultStatus"]) != `"withheld"` {
				t.Fatalf("malformed token accepted: exit=%d %s", exit, raw)
			}
		})
	}
}

func TestReceiptKeySetIsClosed(t *testing.T) {
	always := []string{"reads", "readBytes", "domainMeasurementsAvailable", "processId", "processSha256", "memoryRootId", "helperBuild", "nativeStatus", "outcome", "hold", "elapsedMS", "attempts", "successfulCompletions", "lists", "rows", "listBytes", "applies", "nodesCreated", "nodesUpdated", "nodesUnchanged", "edgesAdded", "edgesUpdated", "edgesRemoved", "affected", "resultStatus"}
	optional := map[string]bool{"nativeErrorCode": true, "receiptStatuses": true, "resolvedIds": true, "invocationId": true, "result": true}
	cases := map[string]struct {
		value     map[string]any
		token     string
		status    string
		correlate bool
	}{
		"carried":       {map[string]any{"summary": map[string]any{"available": true}, "reply": "neutral"}, "0123456789abcdef0123456789abcdef", "carried", true},
		"none_declared": {nil, "0123456789abcdef0123456789abcdef", "none_declared", true},
		"refused":       {map[string]any{"summary": map[string]any{"text": strings.Repeat("x", 16<<10)}, "reply": "neutral"}, "0123456789abcdef0123456789abcdef", "refused", true},
		"withheld":      {nil, "MALFORMED", "withheld", false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			g, o := fixture(t)
			if c.value != nil {
				disclosing(t, g, &o, marked(), c.value)
			}
			o.invocation = c.token
			serveGraph(t, g)
			_, wire, raw := invoke(t, commandArgs(o), snapshotBody)
			if string(wire["resultStatus"]) != `"`+c.status+`"` {
				t.Fatalf("scenario not reached: %s", raw)
			}
			for _, key := range always {
				if _, present := wire[key]; !present {
					t.Fatalf("always-serialized key %s missing: %s", key, raw)
				}
			}
			for key := range wire {
				if !optional[key] && !slices.Contains(always, key) {
					t.Fatalf("unexpected key %s", key)
				}
			}
			_, correlated := wire["invocationId"]
			_, carried := wire["result"]
			if correlated != c.correlate || carried != (c.status == "carried") {
				t.Fatalf("optional key outside its condition: %s", raw)
			}
		})
	}
}

type panickingContext struct{ context.Context }

func (panickingContext) Deadline() (time.Time, bool) { panic("PRIVATE_PANIC_SENTINEL") }

func TestCommandEchoesInvocationIdAfterPanic(t *testing.T) {
	_, o := fixture(t)
	var out bytes.Buffer
	exit := command(panickingContext{context.Background()}, commandArgs(o), strings.NewReader(snapshotBody), &out)
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &wire); err != nil || string(wire["nativeErrorCode"]) != `"internal_failure"` {
		t.Fatalf("panic after flag validation not reached: %s", out.String())
	}
	if exit != 1 || string(wire["invocationId"]) != `"0123456789abcdef0123456789abcdef"` || string(wire["resultStatus"]) != `"withheld"` || strings.Contains(out.String(), "PRIVATE") {
		t.Fatalf("panic receipt lost correlation or status: exit=%d %s", exit, out.String())
	}
}
