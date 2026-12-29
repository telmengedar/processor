package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/process"
)

const withheldCeiling = 60000

type withheldRow struct {
	ID           int64  `json:"id"`
	Part         string `json:"part"`
	Bytes        int    `json:"bytes"`
	StillShown   bool   `json:"stillShown"`
	ThisStepOnly bool   `json:"thisStepOnly"`
}

func notice(part string, bytes int) string {
	return fmt.Sprintf("[not shown: the %s of this node, %d bytes, does not fit in this run; reading the node again is unlikely to fit either]", part, bytes)
}

func recallToJudgement(required bool, exports map[string]any, context ...process.ContextItem) process.Blueprint {
	found := process.ContextItem{Key: "found", Value: binding("transport", "found"), Required: required}
	if exports == nil {
		exports = map[string]any{"found": binding("result", "value")}
	}
	return process.Blueprint{Version: 2, Name: "Recall to judgement", Entry: "lookup", Inputs: map[string]process.Declaration{"big": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{
		{Symbol: "tool", Type: "process-tool", Name: "lookup", Body: process.Tool{Version: 2, Name: "lookup", Description: "Recall fixture memory.", Builtin: "recall", Schema: process.Schema{Type: "object", AdditionalProperties: true}}},
		{Symbol: "lookup", Type: "process-step", Name: "lookup", Body: map[string]any{"version": 2, "key": "lookup", "kind": "action", "input": map[string]any{"query": "q"}, "exports": exports}},
		{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Judge."},
		{Symbol: "judge", Type: "process-step", Name: "judge", Body: process.Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{}, Context: append(context, found)}},
		{Symbol: "done", Type: "process-step", Name: "done", Body: process.Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"reply": "done"}}},
	}, Edges: []process.DraftEdge{{From: "tool", To: "lookup", Role: "tool"}, {From: "prompt", To: "judge", Role: "prompt"}, {From: "lookup", To: "judge", Default: true}, {From: "judge", To: "done", Default: true}}}
}

func runRecall(t *testing.T, b process.Blueprint, rows []loop.Candidate, ceiling int, big string) (process.Response, []completion.Request) {
	t.Helper()
	g, p := authored(t, b)
	requests := []completion.Request{}
	m := modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
		requests = append(requests, r)
		return completion.Result{Text: "ok"}, nil
	})
	engine := &process.Engine{Graph: &boundedRecallGraph{graph: g, rows: rows}, Model: m, ContextBytes: ceiling}
	return engine.Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"big": big}}), requests
}

func completedOnce(t *testing.T, r process.Response, requests []completion.Request) string {
	t.Helper()
	if r.Status != "completed" || len(requests) != 1 {
		t.Fatalf("run did not reach the model once: status=%s error=%+v requests=%d", r.Status, r.Error, len(requests))
	}
	return requests[0].Messages[1].Content
}

func withheldByKey(t *testing.T, trace []process.Trace) map[string][]withheldRow {
	t.Helper()
	found := map[string][]withheldRow{}
	for _, row := range trace {
		var decoded struct {
			Withheld []withheldRow `json:"withheld"`
		}
		if err := json.Unmarshal(mustJSON(t, row), &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Withheld != nil {
			found[row.Key] = append(found[row.Key], decoded.Withheld...)
		}
	}
	return found
}

func shownRows(t *testing.T, content string) []loop.Candidate {
	t.Helper()
	var decoded struct {
		Found []loop.Candidate `json:"found"`
	}
	if err := json.Unmarshal([]byte(content), &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded.Found
}

func oneLargeOneSmall(size int) []loop.Candidate {
	return []loop.Candidate{
		{ID: 93, Type: "memory", Name: "large", Similarity: .9, Content: strings.Repeat("L", size)},
		{ID: 91, Type: "memory", Name: "small", Similarity: .5, Content: "small-sentinel"},
	}
}

func assertLargeRowWithheld(t *testing.T, size int, step string) {
	t.Helper()
	rows := oneLargeOneSmall(size)
	r, requests := runRecall(t, recallToJudgement(true, nil), rows, withheldCeiling, "x")
	sent := completedOnce(t, r, requests)
	want := oneLargeOneSmall(size)
	want[0].Content = notice("content", size)
	if got := shownRows(t, sent); !reflect.DeepEqual(got, want) {
		t.Fatalf("judge saw %+v, want %+v", got, want)
	}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, map[string][]withheldRow{step: {{ID: 93, Part: "content", Bytes: size}}}) {
		t.Fatalf("withheld = %v", got)
	}
	judge := r.Trace[1]
	free, freeRequests := runRecall(t, recallToJudgement(true, nil), oneLargeOneSmall(size), 0, "x")
	completedOnce(t, free, freeRequests)
	carried := rows
	if step == "lookup" {
		carried = want
	}
	if judge.InputHash != free.Trace[1].InputHash || judge.TransportHash != process.Hash(string(mustJSON(t, map[string]any{"found": carried}))) {
		t.Fatal("input or transport hash does not describe what the step started with")
	}
	if judge.Context[0].Hash != process.Hash(string(mustJSON(t, want))) {
		t.Fatalf("context hash does not describe what was shown: %+v", judge.Context)
	}
	if rows[0].Content != strings.Repeat("L", size) {
		t.Fatal("the graph client's own row was changed")
	}
	if !slices.Equal(r.Trace[0].Recalled, []int64{93, 91}) {
		t.Fatalf("recalled = %v", r.Trace[0].Recalled)
	}
}

func TestV2RecallRowLargerThanTheCeilingLeavesTheRunGoing(t *testing.T) {
	t.Parallel()
	assertLargeRowWithheld(t, 186766, "lookup")
}

func TestV2RecallRowThatOnlyFailsTheJudgementLeavesTheRunGoing(t *testing.T) {
	t.Parallel()
	assertLargeRowWithheld(t, 35000, "judge")
}

func TestV2RecallRowsTooLargeTogetherLoseOnlyAsManyTextsAsNeeded(t *testing.T) {
	t.Parallel()
	const size = 11000
	rows := []loop.Candidate{}
	for id := int64(1); id <= 6; id++ {
		rows = append(rows, loop.Candidate{ID: id, Content: strings.Repeat(string(rune('a'+id)), size)})
	}
	r, requests := runRecall(t, recallToJudgement(true, nil), rows, withheldCeiling, "x")
	got := shownRows(t, completedOnce(t, r, requests))
	want := slices.Clone(rows)
	for i := 2; i < 6; i++ {
		want[i].Content = notice("content", size)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("judge did not see two whole rows and four notices in rank order: %d rows", len(got))
	}
	wantRecord := map[string][]withheldRow{"lookup": {{ID: 6, Part: "content", Bytes: size}}, "judge": {{ID: 5, Part: "content", Bytes: size}, {ID: 4, Part: "content", Bytes: size}, {ID: 3, Part: "content", Bytes: size}}}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, wantRecord) {
		t.Fatalf("withheld = %v", got)
	}
	used := len(mustJSON(t, requests[0].Messages)) + len(mustJSON(t, map[string]any{"found": want}))
	if used > withheldCeiling || used+2*(size-len(notice("content", size))) <= withheldCeiling {
		t.Fatalf("used %d of %d: one text too few or too many was replaced", used, withheldCeiling)
	}
}

func TestV2OptionalRecallShowsNoticesInsteadOfVanishing(t *testing.T) {
	t.Parallel()
	r, requests := runRecall(t, recallToJudgement(false, nil), oneLargeOneSmall(35000), withheldCeiling, "x")
	got := shownRows(t, completedOnce(t, r, requests))
	if len(got) != 2 || got[0].Content != notice("content", 35000) || got[1].Content != "small-sentinel" {
		t.Fatalf("judge saw %+v", got)
	}
	if !r.Trace[1].Context[0].Included {
		t.Fatalf("optional recall not admitted: %+v", r.Trace[1].Context)
	}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: 35000, ThisStepOnly: true}}}) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2OptionalItemNeverCostsARequiredRecallItsText(t *testing.T) {
	t.Parallel()
	again := process.ContextItem{Key: "again", Value: binding("transport", "found")}
	r, requests := runRecall(t, recallToJudgement(true, nil, again), oneLargeOneSmall(25000), withheldCeiling, "x")
	got := shownRows(t, completedOnce(t, r, requests))
	if len(got) != 2 || got[0].Content != strings.Repeat("L", 25000) {
		t.Fatal("the required recall lost its text")
	}
	if admissions := r.Trace[1].Context; !admissions[0].Included || !admissions[1].Included {
		t.Fatalf("admissions = %+v", admissions)
	}
	want := map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: 25000, StillShown: true, ThisStepOnly: true}}}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2ModelSelectedRecallWithAnOversizedRowLeavesTheRunGoing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		size int
		step string
	}{
		"only the judgement is too small":    {35000, "assess_again"},
		"the dispatched result is too large": {186766, "execute_tool"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, _ := authored(t, v2Blueprint(t))
			graph := twoRecalled(g)
			requests := []completion.Request{}
			m := modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
				requests = append(requests, r)
				if len(requests) == 1 {
					graph.rows = oneLargeOneSmall(tc.size)
					return completion.Result{Calls: []completion.Call{{ID: "c", Name: "recall", Arguments: json.RawMessage(`{"query":"more"}`)}}, FinishReason: "tool_calls"}, nil
				}
				return completion.Result{Text: "ACCEPT", FinishReason: "stop"}, nil
			})
			r := (&process.Engine{Graph: graph, Model: m, ContextBytes: withheldCeiling}).Run(context.Background(), process.Request{Process: "Gangolf Chat v2", Arguments: map[string]any{"message": "hi", "persona": 90}})
			if r.Status != "completed" {
				t.Fatalf("run did not complete: %+v", r.Error)
			}
			round := requests[1].Messages[len(requests[1].Messages)-1]
			if round.Role != "tool" || !strings.Contains(round.Content, notice("content", tc.size)) || !strings.Contains(round.Content, "small-sentinel") || strings.Contains(round.Content, "LLLL") {
				t.Fatalf("tool result shown to the judge: %s %d bytes", round.Role, len(round.Content))
			}
			if strings.Contains(requests[1].Messages[1].Content, "LLLL") {
				t.Fatal("the prompt still carries the large text")
			}
			if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, map[string][]withheldRow{tc.step: {{ID: 93, Part: "content", Bytes: tc.size}}}) {
				t.Fatalf("withheld = %v", got)
			}
		})
	}
}

func TestV2RecallKeepsAFittingSubstanceBesideAWithheldContent(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 93, Content: strings.Repeat("L", 70000), Substance: "condensed-sentinel"}}
	r, requests := runRecall(t, recallToJudgement(true, nil), rows, withheldCeiling, "x")
	got := shownRows(t, completedOnce(t, r, requests))
	if len(got) != 1 || got[0].Content != notice("content", 70000) || got[0].Substance != "condensed-sentinel" {
		t.Fatalf("judge saw %+v", got)
	}
}

func TestV2RecallThatFitsIsUnchangedAndRecordsNothingWithheld(t *testing.T) {
	t.Parallel()
	free, freeRequests := runRecall(t, recallToJudgement(true, nil), oneLargeOneSmall(1000), 0, "x")
	bounded, boundedRequests := runRecall(t, recallToJudgement(true, nil), oneLargeOneSmall(1000), withheldCeiling, "x")
	if completedOnce(t, free, freeRequests) != completedOnce(t, bounded, boundedRequests) {
		t.Fatal("a ceiling that is not reached changed the prompt")
	}
	if strings.Contains(string(mustJSON(t, bounded.Trace)), "withheld") {
		t.Fatalf("a fitting run records withheld rows: %s", mustJSON(t, bounded.Trace))
	}
}

func TestV2RunThatCannotFitWithNoticesFailsAsBefore(t *testing.T) {
	t.Parallel()
	withBig := map[string]any{"found": binding("result", "value"), "big": binding("argument", "big")}
	huge := process.ContextItem{Key: "huge", Value: strings.Repeat("h", 70000), Required: true}
	for name, tc := range map[string]struct {
		blueprint process.Blueprint
		big, code string
		rows      int
	}{
		"carried data":     {recallToJudgement(true, withBig), strings.Repeat("b", 70000), "transport_bound", 1},
		"required context": {recallToJudgement(true, nil, huge), "x", "context_bound", 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, requests := runRecall(t, tc.blueprint, oneLargeOneSmall(25000), withheldCeiling, tc.big)
			if r.Status != "failed" || r.Error == nil || r.Error.Code != tc.code || len(r.Trace) != tc.rows || len(requests) != 0 {
				t.Fatalf("run did not fail as before: error=%+v rows=%d requests=%d", r.Error, len(r.Trace), len(requests))
			}
			if got := withheldByKey(t, r.Trace); len(got) != 0 {
				t.Fatalf("withheld = %v", got)
			}
		})
	}
}

func TestV2OptionalItemThatCannotFitIsDroppedAndLeavesTheRowsWhole(t *testing.T) {
	t.Parallel()
	bundle := process.ContextItem{Key: "bundle", Value: map[string]any{"rows": binding("transport", "found"), "pad": strings.Repeat("p", 70000)}}
	r, requests := runRecall(t, recallToJudgement(false, nil, bundle), oneLargeOneSmall(1000), withheldCeiling, "x")
	got := shownRows(t, completedOnce(t, r, requests))
	if admissions := r.Trace[1].Context; admissions[0].Included || !admissions[1].Included {
		t.Fatalf("admissions = %+v", admissions)
	}
	if !reflect.DeepEqual(got, oneLargeOneSmall(1000)) {
		t.Fatalf("the dropped item left its rows replaced: %+v", got)
	}
	if got := withheldByKey(t, r.Trace); len(got) != 0 {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2RecallResultCarriedTwiceIsRecordedOnce(t *testing.T) {
	t.Parallel()
	twice := map[string]any{"found": binding("result", "value"), "copy": binding("result", "value")}
	r, requests := runRecall(t, recallToJudgement(true, twice), oneLargeOneSmall(186766), withheldCeiling, "x")
	completedOnce(t, r, requests)
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, map[string][]withheldRow{"lookup": {{ID: 93, Part: "content", Bytes: 186766}}}) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2ANoticeIsNeverReplacedAgain(t *testing.T) {
	t.Parallel()
	b := recallToJudgement(true, nil)
	first, requests := runRecall(t, b, oneLargeOneSmall(186766), withheldCeiling, "x")
	shown := shownRows(t, completedOnce(t, first, requests))
	used := len(mustJSON(t, requests[0].Messages)) + len(mustJSON(t, map[string]any{"found": shown}))
	r, requests := runRecall(t, b, oneLargeOneSmall(186766), used-1, "x")
	if r.Error == nil || r.Error.Code != "context_bound" || len(r.Trace) != 2 || len(requests) != 0 {
		t.Fatalf("run did not fail at the judgement: error=%+v rows=%d", r.Error, len(r.Trace))
	}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, map[string][]withheldRow{"lookup": {{ID: 93, Part: "content", Bytes: 186766}}}) {
		t.Fatalf("withheld = %v", got)
	}
}

func twoRecallSteps() process.Blueprint {
	b := recallToJudgement(true, map[string]any{"a": binding("result", "value")})
	b.Nodes = append(b.Nodes, process.DraftNode{Symbol: "second", Type: "process-step", Name: "second", Body: map[string]any{"version": 2, "key": "second", "kind": "action", "input": map[string]any{"query": "again"}, "exports": map[string]any{"a": binding("transport", "a"), "found": binding("result", "value")}}})
	b.Nodes[3].Body = process.Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{}, Context: []process.ContextItem{{Key: "found", Value: binding("transport", "found"), Required: true}, {Key: "a", Value: binding("transport", "a"), Required: true}}}
	b.Edges = []process.DraftEdge{{From: "tool", To: "lookup", Role: "tool"}, {From: "tool", To: "second", Role: "tool"}, {From: "prompt", To: "judge", Role: "prompt"}, {From: "lookup", To: "second", Default: true}, {From: "second", To: "judge", Default: true}, {From: "judge", To: "done", Default: true}}
	return b
}

func TestV2SameNodeFromTwoRecallsIsStillShownWhenOneStaysWhole(t *testing.T) {
	t.Parallel()
	r, requests := runRecall(t, twoRecallSteps(), oneLargeOneSmall(25000), withheldCeiling, "x")
	sent := completedOnce(t, r, requests)
	if strings.Count(sent, strings.Repeat("L", 25000)) != 1 || !strings.Contains(sent, notice("content", 25000)) {
		t.Fatal("the judge did not get one whole copy and one notice")
	}
	want := map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: 25000, StillShown: true}}}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2TextReplacedAtHandOffAfterTheJudgeReadItIsStillShown(t *testing.T) {
	t.Parallel()
	b := recallToJudgement(true, nil)
	b.Nodes[3].Body = process.Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{}, Context: []process.ContextItem{{Key: "found", Value: binding("transport", "found"), Required: true}}, Exports: map[string]any{"found": binding("transport", "found"), "answer": binding("result", "reply")}}
	g, p := authored(t, b)
	sent := ""
	m := modelFunc(func(_ context.Context, r completion.Request) (completion.Result, error) {
		sent = r.Messages[1].Content
		return completion.Result{Text: strings.Repeat("a", 40000)}, nil
	})
	r := (&process.Engine{Graph: &boundedRecallGraph{graph: g, rows: oneLargeOneSmall(25000)}, Model: m, ContextBytes: withheldCeiling}).Run(context.Background(), process.Request{ProcessID: p.ProcessID, Arguments: map[string]any{"big": "x"}})
	if r.Status != "completed" || !strings.Contains(sent, strings.Repeat("L", 25000)) {
		t.Fatalf("the judge did not read the whole row: %+v", r.Error)
	}
	want := map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: 25000, StillShown: true}}}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2OptionalNoticeLeavesLaterStepsTheFullText(t *testing.T) {
	t.Parallel()
	b := recallToJudgement(false, nil)
	b.Outputs = map[string]process.Declaration{"result": {Type: "object"}}
	b.Nodes[3].Body = process.Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{}, Context: []process.ContextItem{{Key: "found", Value: binding("transport", "found")}}, Exports: map[string]any{"found": binding("transport", "found")}}
	b.Nodes[4].Body = process.Step{Version: 2, Key: "done", Kind: "return", Output: map[string]any{"result": map[string]any{"rows": binding("transport", "found")}}}
	r, requests := runRecall(t, b, oneLargeOneSmall(35000), withheldCeiling, "x")
	if got := shownRows(t, completedOnce(t, r, requests)); got[0].Content != notice("content", 35000) {
		t.Fatalf("judge saw %+v", got[0].ID)
	}
	if !strings.Contains(string(mustJSON(t, r.Output)), strings.Repeat("L", 35000)) {
		t.Fatal("the caller lost the text")
	}
	want := map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: 35000, ThisStepOnly: true}}}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2OptionalNoticesNeverPushOutAnotherOptionalItem(t *testing.T) {
	t.Parallel()
	later := process.ContextItem{Key: "later", Value: strings.Repeat("z", 20000)}
	alone := recallToJudgement(false, nil, later)
	alone.Nodes[3].Body = process.Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{}, Context: []process.ContextItem{later}}
	free, freeRequests := runRecall(t, alone, oneLargeOneSmall(35000), 0, "x")
	completedOnce(t, free, freeRequests)
	exact := len(mustJSON(t, freeRequests[0].Messages)) + len(mustJSON(t, map[string]any{"found": oneLargeOneSmall(35000)}))
	b := recallToJudgement(false, nil)
	b.Nodes[3].Body = process.Step{Version: 2, Key: "judge", Kind: "judgement", Input: map[string]any{}, Context: []process.ContextItem{{Key: "found", Value: binding("transport", "found")}, later}}
	r, requests := runRecall(t, b, oneLargeOneSmall(35000), exact, "x")
	completedOnce(t, r, requests)
	if admissions := r.Trace[1].Context; admissions[0].Included || !admissions[1].Included {
		t.Fatalf("admissions = %+v", admissions)
	}
}

func TestV2OptionalNoticeLeavesTheSameRowsElsewhereInThePromptWhole(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		input map[string]any
		first []process.ContextItem
	}{
		"rows in the step input":   {input: map[string]any{"rows": binding("transport", "found")}},
		"rows in an admitted slot": {input: map[string]any{}, first: []process.ContextItem{{Key: "first", Value: binding("transport", "found")}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := recallToJudgement(false, nil)
			bundle := process.ContextItem{Key: "bundle", Value: map[string]any{"rows": binding("transport", "found")}}
			b.Nodes[3].Body = process.Step{Version: 2, Key: "judge", Kind: "judgement", Input: tc.input, Context: append(tc.first, bundle)}
			r, requests := runRecall(t, b, oneLargeOneSmall(25000), withheldCeiling, "x")
			sent := completedOnce(t, r, requests)
			if strings.Count(sent, strings.Repeat("L", 25000)) != 1 || !strings.Contains(sent, notice("content", 25000)) {
				t.Fatal("the text already shown was replaced")
			}
			want := map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: 25000, StillShown: true, ThisStepOnly: true}}}
			if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
				t.Fatalf("withheld = %v", got)
			}
		})
	}
}

func TestV2TwoOptionalSlotsOfOneRecallAreRecordedOnce(t *testing.T) {
	t.Parallel()
	again := process.ContextItem{Key: "again", Value: binding("transport", "found")}
	r, requests := runRecall(t, recallToJudgement(false, nil, again), oneLargeOneSmall(35000), withheldCeiling, "x")
	completedOnce(t, r, requests)
	if admissions := r.Trace[1].Context; !admissions[0].Included || !admissions[1].Included {
		t.Fatalf("admissions = %+v", admissions)
	}
	want := map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: 35000, ThisStepOnly: true}}}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2ANoticeIsNeverReplacedAgainInAnOptionalItem(t *testing.T) {
	t.Parallel()
	b := recallToJudgement(false, nil)
	first, requests := runRecall(t, b, oneLargeOneSmall(186766), withheldCeiling, "x")
	shown := shownRows(t, completedOnce(t, first, requests))
	used := len(mustJSON(t, requests[0].Messages)) + len(mustJSON(t, map[string]any{"found": shown}))
	r, requests := runRecall(t, b, oneLargeOneSmall(186766), used-1, "x")
	completedOnce(t, r, requests)
	if r.Trace[1].Context[0].Included {
		t.Fatalf("admissions = %+v", r.Trace[1].Context)
	}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, map[string][]withheldRow{"lookup": {{ID: 93, Part: "content", Bytes: 186766}}}) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestV2TheLargestTextIsReplacedFirst(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 93, Content: strings.Repeat("L", 40000)}, {ID: 91, Content: strings.Repeat("s", 5000)}}
	r, requests := runRecall(t, recallToJudgement(true, nil), rows, withheldCeiling, "x")
	got := shownRows(t, completedOnce(t, r, requests))
	if got[0].Content != notice("content", 40000) || got[1].Content != strings.Repeat("s", 5000) {
		t.Fatalf("the smaller text did not stay whole")
	}
	if record := withheldByKey(t, r.Trace); !reflect.DeepEqual(record, map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: 40000}}}) {
		t.Fatalf("withheld = %v", record)
	}
}

func TestV2AnOversizedSubstanceIsReplaced(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 93, Content: "content-sentinel", Substance: strings.Repeat("S", 70000)}}
	r, requests := runRecall(t, recallToJudgement(true, nil), rows, withheldCeiling, "x")
	got := shownRows(t, completedOnce(t, r, requests))
	if got[0].Substance != notice("substance", 70000) || got[0].Content != "content-sentinel" {
		t.Fatalf("judge saw %+v", got)
	}
	if record := withheldByKey(t, r.Trace); !reflect.DeepEqual(record, map[string][]withheldRow{"lookup": {{ID: 93, Part: "substance", Bytes: 70000}}}) {
		t.Fatalf("withheld = %v", record)
	}
}

func TestV2ATextShorterThanItsNoticeIsNeverReplaced(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 93, Content: strings.Repeat("<", 100)}}
	b := recallToJudgement(true, nil)
	first, requests := runRecall(t, b, rows, 0, "x")
	completedOnce(t, first, requests)
	exact := len(mustJSON(t, requests[0].Messages)) + len(mustJSON(t, map[string]any{"found": rows}))
	r, requests := runRecall(t, b, rows, exact-1, "x")
	if r.Error == nil || r.Error.Code != "context_bound" || len(requests) != 0 {
		t.Fatalf("a text shorter than its notice was replaced: %+v", r.Error)
	}
}

func TestV2TwoRowsCarriedTwiceAreEachRecordedOnce(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 93, Content: strings.Repeat("L", 186766)}, {ID: 91, Content: strings.Repeat("M", 186000)}}
	twice := map[string]any{"found": binding("result", "value"), "copy": binding("result", "value")}
	r, requests := runRecall(t, recallToJudgement(true, twice), rows, withheldCeiling, "x")
	completedOnce(t, r, requests)
	want := map[string][]withheldRow{"lookup": {{ID: 93, Part: "content", Bytes: 186766}, {ID: 91, Part: "content", Bytes: 186000}}}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
		t.Fatalf("withheld = %v", got)
	}
}

func TestTraceNamesTheRowsBoundedRecallExcluded(t *testing.T) {
	t.Parallel()
	rows := []loop.Candidate{{ID: 1001, Content: strings.Repeat("large", 1000)}, {ID: 1002, Content: "small"}}
	_, r, out := boundedRun(t, rows, map[string]any{"query": "q", "maxBytes": 1024}, nil)
	if admitted := out["value"].([]any); len(admitted) != 1 || len(out["admission"].(map[string]any)) != 4 {
		t.Fatalf("result changed: %v", out)
	}
	want := map[string][]withheldRow{"lookup": {{ID: 1001, Part: "row", Bytes: len(mustJSON(t, rows[0]))}}}
	if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
		t.Fatalf("withheld = %v, want %v", got, want)
	}
}

func TestV2TextThatJSONEscapesIsRecordedAsStillShown(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"line breaks and quotes": "she said \"later\"\n\tand left\n",
		"markup characters":      "<b>fish & chips</b> ",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rows := []loop.Candidate{{ID: 93, Content: strings.Repeat(line, 12000/len(line))}}
			free, freeRequests := runRecall(t, twoRecallSteps(), rows, 0, "x")
			completedOnce(t, free, freeRequests)
			kept := map[string]any{"a": rows, "found": rows}
			exact := len(mustJSON(t, freeRequests[0].Messages)) + len(mustJSON(t, kept))
			r, requests := runRecall(t, twoRecallSteps(), rows, exact-1, "x")
			if got := completedOnce(t, r, requests); !strings.Contains(got, notice("content", len(rows[0].Content))) {
				t.Fatal("nothing was replaced")
			}
			want := map[string][]withheldRow{"judge": {{ID: 93, Part: "content", Bytes: len(rows[0].Content), StillShown: true}}}
			if got := withheldByKey(t, r.Trace); !reflect.DeepEqual(got, want) {
				t.Fatalf("withheld = %v", got)
			}
		})
	}
}
