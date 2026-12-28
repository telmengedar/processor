package openaicompat

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type sampledCall struct {
	body     string
	reported loop.Sampling
}

func callsOfEveryKind(t *testing.T, profile string, configured loop.Sampling, override *float64) map[string]sampledCall {
	t.Helper()
	var body string
	c, err := NewClient("https://contained.invalid", "model", "", configured, &http.Client{Transport: profileTransport(func(r *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		body = string(raw)
		return profileResponse(200, `{"model":"m","choices":[{"finish_reason":"stop","message":{"content":"reply"}}]}`), nil
	})}).WithProfile(profileForTest(t, profile))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	calls := map[string]sampledCall{}
	record := func(kind string, reported loop.Sampling, err error) {
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if body == "" {
			t.Fatalf("%s: no request was sent", kind)
		}
		calls[kind] = sampledCall{body: body, reported: reported}
		body = ""
	}
	for kind, in := range map[string]loop.JudgeInput{
		"answering":       {Input: "in", Offered: []string{loop.ToolRecall}, Temperature: override},
		"structured read": {Input: "in", StructuredAllowedActions: []string{"answer"}, Temperature: override},
		"note decision":   {Input: "in", NoteDecisionOutput: true, Temperature: override},
	} {
		result, err := c.Judge(ctx, in)
		record(kind, result.Sampling, err)
	}
	completed, err := c.Complete(ctx, completion.Request{Messages: []completion.Message{{Role: "user", Content: "in"}}, Temperature: override})
	record("process step", loop.Sampling{Temperature: completed.Temperature}, err)
	condensed, err := c.Condense(ctx, "prompt", 8)
	record("condense and fill", loop.Sampling{Temperature: condensed.Sampling.Temperature, TopP: condensed.Sampling.TopP}, err)
	derived, err := c.Derive(ctx, "prompt", 8, false)
	if derived.Sampling == nil {
		t.Fatalf("derivation reports no sampling record: %v", err)
	}
	record("derivation", *derived.Sampling, err)
	return calls
}

func TestAProfileWithoutSamplingSendsAndReportsNoneOnEveryCallKind(t *testing.T) {
	const omitting, sending = `{"version":1,"sampling":"none"}`, `{"version":1}`
	for name, override := range map[string]*float64{"deployment only": nil, "call override": floatPtr(0.7), "override of zero": floatPtr(0)} {
		t.Run(name, func(t *testing.T) {
			configured := loop.Sampling{Temperature: floatPtr(0.2), TopP: floatPtr(0.9)}
			got := callsOfEveryKind(t, omitting, configured, override)
			unsampled := callsOfEveryKind(t, sending, loop.Sampling{}, nil)
			control := callsOfEveryKind(t, sending, configured, override)
			if len(got) != 6 {
				t.Fatalf("calls = %d, want 6", len(got))
			}
			for kind, call := range got {
				sent := topLevelKeys(t, []byte(control[kind].body))
				if sent["temperature"] == nil || sent["top_p"] == nil {
					t.Fatalf("%s: control request carries no sampling: %s", kind, control[kind].body)
				}
				keys := topLevelKeys(t, []byte(call.body))
				for _, key := range []string{"temperature", "top_p", "top_k"} {
					if _, present := keys[key]; present {
						t.Errorf("%s: request carries %s: %s", kind, key, call.body)
					}
				}
				if call.body != unsampled[kind].body {
					t.Errorf("%s: request = %s, want %s", kind, call.body, unsampled[kind].body)
				}
				if call.reported != (loop.Sampling{}) {
					t.Errorf("%s: reports %+v for a request that carried none", kind, call.reported)
				}
			}
		})
	}
}
