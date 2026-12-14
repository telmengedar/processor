package process

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/openaicompat"
	"github.com/telmengedar/processor/internal/openaiprofile"
)

func TestNativeProfileRefusalChargesOnceAndNeverRetries(t *testing.T) {
	for _, class := range []string{"budget_refused", "rate_limited"} {
		for _, emptyFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/emptyFirst=%v", class, emptyFirst), func(t *testing.T) {
				temperature := 0.3
				g := &draftGraph{nodes: map[int64]loop.Anchor{}}
				b := Blueprint{Version: 2, Name: "profile budget", Entry: "judge", MaxJudgements: 2, Inputs: map[string]Declaration{"task": {Type: "string"}}, Outputs: map[string]Declaration{"answer": {Type: "string"}}, Nodes: []DraftNode{
					{Symbol: "judge", Type: "process-step", Name: "judge", Body: Step{Version: 2, Key: "judge", Kind: "judgement", NoAnswerRetry: &RetryPolicy{Attempts: 3, Temperature: &temperature}}},
					{Symbol: "prompt", Type: "process-prompt-template", Name: "prompt", Body: "Answer"},
					{Symbol: "end", Type: "process-step", Name: "end", Body: Step{Version: 2, Key: "end", Kind: "return", Output: map[string]any{"answer": "done"}}},
				}, Edges: []DraftEdge{{From: "prompt", To: "judge", Role: "prompt"}, {From: "judge", To: "end", Default: true}}}
				if !emptyFirst {
					b.MaxJudgements = 1
				}
				p, err := Import(context.Background(), g, b)
				if err != nil {
					t.Fatal(err)
				}
				wantCalls := 1
				if emptyFirst {
					wantCalls = 2
				}
				usage := &TaskUsage{ModelCalls: 16 - wantCalls}
				scope := &taskScope{pin: Member{ID: p.ProcessID, SHA256: Hash(g.nodes[p.ProcessID].Content)}, operator: &Operator{}, budget: usage}
				profile, err := openaiprofile.Parse(`{"version":1,"refusals":[{"status":429,"code":"configured-refusal","class":"` + class + `"}]}`)
				if err != nil {
					t.Fatal(err)
				}
				calls := 0
				c, err := openaicompat.NewClient("https://contained.invalid", "opaque", "", loop.Sampling{}, &http.Client{Transport: profileTransport(func(*http.Request) (*http.Response, error) {
					calls++
					body, status := `{"error":{"code":"configured-refusal","message":"synthetic-private"}}`, 429
					if emptyFirst && calls == 1 {
						body, status = `{"choices":[{"finish_reason":"stop","message":{"content":""}}]}`, 200
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
				})}).WithProfile(profile)
				if err != nil {
					t.Fatal(err)
				}
				override := "other-model"
				rejected := (&Engine{Graph: g, Model: c}).Run(context.Background(), Request{ProcessID: p.ProcessID, Model: &override, Arguments: map[string]any{"task": "task"}})
				if rejected.Error == nil || rejected.Error.Code != "invalid_model" || calls != 0 {
					t.Fatal("profile added native model selection")
				}
				wrapped := completionModel(func(ctx context.Context, in completion.Request) (completion.Result, error) {
					r, e := c.Complete(ctx, in)
					if e != nil {
						return r, fmt.Errorf("generic wrap: %w", e)
					}
					return r, nil
				})
				r := (&Engine{Graph: g, Model: wrapped, scope: scope}).Run(context.Background(), Request{ProcessID: p.ProcessID, Arguments: map[string]any{"task": "task"}})
				want := "model_" + class
				if r.Error == nil || r.Error.Code != want || calls != wantCalls || usage.ModelCalls != 16 || len(r.Trace) != 1 {
					t.Fatalf("call accounting/refusal: %+v calls=%d usage=%+v", r, calls, usage)
				}
				if emptyFirst {
					if len(r.Trace[0].Attempts) != 2 || r.Trace[0].Attempts[0].Outcome != "no_answer" || r.Trace[0].Attempts[1].Outcome != want {
						t.Fatal("attempt refusal kind lost")
					}
				}
				if strings.Contains(r.Error.Message, "synthetic-private") {
					t.Fatal("private error leaked")
				}
			})
		}
	}
}
