package ollama

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestCompleteSendsAndReportsTheStepSampling(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		configured *float64
		request    completion.Request
		wantTemp   *float64
		wantPen    *float64
	}{
		"nothing configured or chosen":     {},
		"the configured temperature":       {configured: floatPtr(0.2), wantTemp: floatPtr(0.2)},
		"a chosen temperature":             {configured: floatPtr(0.2), request: completion.Request{Temperature: floatPtr(0.3)}, wantTemp: floatPtr(0.3)},
		"a chosen temperature of zero":     {configured: floatPtr(0.2), request: completion.Request{Temperature: floatPtr(0)}, wantTemp: floatPtr(0)},
		"a penalty alone":                  {request: completion.Request{FrequencyPenalty: floatPtr(0.3)}, wantPen: floatPtr(0.3)},
		"a negative penalty":               {request: completion.Request{FrequencyPenalty: floatPtr(-2)}, wantPen: floatPtr(-2)},
		"a penalty of zero":                {request: completion.Request{FrequencyPenalty: floatPtr(0)}, wantPen: floatPtr(0)},
		"temperature and penalty together": {request: completion.Request{Temperature: floatPtr(1.5), FrequencyPenalty: floatPtr(2.5)}, wantTemp: floatPtr(1.5), wantPen: floatPtr(2.5)},
	}
	for name, tc := range cases {
		srv, captured := capturingServer(t, doneResponse)
		c := NewClient(srv.URL, "model-x", "", loop.Sampling{Temperature: tc.configured}, srv.Client())
		tc.request.Messages = []completion.Message{{Role: "user", Content: "hi"}}

		result, err := c.Complete(context.Background(), tc.request)
		if err != nil {
			t.Fatalf("%s: Complete: %v", name, err)
		}

		options := decodedOptions(t, captured.Body)
		for field, want := range map[string]*float64{"temperature": tc.wantTemp, "frequency_penalty": tc.wantPen} {
			raw, present := options[field]
			if (want != nil) != present {
				t.Fatalf("%s: options.%s present=%v, want %v", name, field, present, want != nil)
			}
			if present {
				var got float64
				if err := json.Unmarshal(raw, &got); err != nil || got != *want {
					t.Errorf("%s: options.%s = %s, want %v", name, field, raw, *want)
				}
			}
		}
		if _, atTop := topLevelKeys(t, captured.Body)["frequency_penalty"]; atTop {
			t.Errorf("%s: this protocol spells the penalty under options", name)
		}
		if !reflect.DeepEqual(result.Temperature, tc.wantTemp) || !reflect.DeepEqual(result.FrequencyPenalty, tc.wantPen) {
			t.Errorf("%s: result reports %v and %v, want what the request carried, %v and %v", name, deref(result.Temperature), deref(result.FrequencyPenalty), deref(tc.wantTemp), deref(tc.wantPen))
		}
	}
}

func deref(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}
