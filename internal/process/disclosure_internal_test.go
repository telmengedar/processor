package process

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDisclosedOutputCarriesNativeValuesAsJSON(t *testing.T) {
	outputs := map[string]Declaration{"summary": {Type: "object", Disclose: true}}
	rows := map[string]any{"nodes": []any{map[string]any{"id": 7, "name": "RAW_ROW_SENTINEL"}}}
	report := GraphApplyReport{Status: "COMPLETED", NodesCreated: 1, Error: "PROVIDER_SENTINEL"}
	for name, c := range map[string]struct{ native, plain any }{
		"budgeted-graph-listing": {&graphListPayload{data: rows, origin: &graphListOrigin{budget: 1 << 20}}, rows},
		"selection-capability":   {&capability{token: "issued-token", phase: "selection"}, "issued-token"},
		"apply-receipt":          {&graphApplyReceipt{report}, jsonValue(report)},
	} {
		t.Run(name, func(t *testing.T) {
			wrap := func(v any) map[string]any {
				return map[string]any{"summary": map[string]any{"nested": map[string]any{"items": []any{v}}}}
			}
			raw, declared, err := Disclosure(outputs, wrap(c.native))
			var carried any
			if !declared || err != nil || json.Unmarshal(raw, &carried) != nil {
				t.Fatalf("native value not carried: %s, %v", raw, err)
			}
			if want := jsonValue(wrap(c.plain)["summary"]); !reflect.DeepEqual(jsonValue(carried), want) {
				t.Fatalf("carried %s, want the plain JSON %v", raw, want)
			}
		})
	}
}
