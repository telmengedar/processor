package process

import "testing"

func TestThinkingStepRetainsStrictJSONPolicy(t *testing.T) {
	for _, raw := range []string{`{"version":2,"kind":"judgement","key":"j","thinking":false,"thinking":true}`, `{"version":2,"kind":"judgement","key":"j","thinking":false,"unknown":0}`, `{"version":2,"kind":"judgement","key":"j","thinking":null}`} {
		var step Step
		if err := decode(raw, &step); err == nil {
			t.Fatalf("strict decoder accepted %s", raw)
		}
	}
}

func TestModelStepRetainsStrictJSONPolicy(t *testing.T) {
	for _, raw := range []string{`{"version":2,"kind":"judgement","key":"j","model":"a","model":"b"}`, `{"version":2,"kind":"judgement","key":"j","model":"a","unknown":0}`, `{"version":2,"kind":"judgement","key":"j","model":null}`} {
		var step Step
		if err := decode(raw, &step); err == nil {
			t.Fatalf("strict decoder accepted %s", raw)
		}
	}
}
