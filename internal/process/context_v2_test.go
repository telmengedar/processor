package process

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

const boundaryBytes = 32 << 10

func TestV2IncomingTransportAndRenderedContextShareBound(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: strings.Repeat("{{context.message}}", 200), Context: []ContextItem{{Key: "message", Value: strings.Repeat("x", 100), Required: true}}}
	r := &transportRuntime{data: map[string]any{"intentional_background": strings.Repeat("b", 14000)}, bound: boundaryBytes}
	messages, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, r)
	typed, ok := err.(*Error)
	if !ok || typed.Code != "context_bound" || len(messages) != 0 {
		t.Fatalf("combined context exceeded the bound without rejection: error=%v messages=%d", err, len(messages))
	}
}

func TestContextCeiling_OfTwoLimits_TakesTheSmallerOneThatIsSet(t *testing.T) {
	t.Parallel()
	for _, row := range []struct{ deployment, definition, want int }{
		{0, 0, math.MaxInt},
		{4096, 0, 4096},
		{0, 8192, 8192},
		{4096, 8192, 4096},
		{8192, 4096, 4096},
	} {
		if got := contextCeiling(row.deployment, row.definition); got != row.want {
			t.Errorf("contextCeiling(%d, %d) = %d, want %d", row.deployment, row.definition, got, row.want)
		}
	}
}

func TestV2RaisedBoundAdmitsTheContextTheDefaultBoundRefuses(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: strings.Repeat("{{context.message}}", 200), Context: []ContextItem{{Key: "message", Value: strings.Repeat("x", 100), Required: true}}}
	data := map[string]any{"intentional_background": strings.Repeat("b", 14000)}

	_, _, _, refused := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: boundaryBytes})
	if typed, ok := refused.(*Error); !ok || typed.Code != "context_bound" {
		t.Fatalf("lower bound did not refuse the context, so this test proves nothing: %v", refused)
	}

	messages, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: 96 << 10})
	if err != nil || len(messages) != 2 {
		t.Fatalf("raised bound refused the context: error=%v messages=%d", err, len(messages))
	}
}

func TestV2RaisedBoundStillRefusesContextBeyondIt(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: strings.Repeat("{{context.message}}", 200), Context: []ContextItem{{Key: "message", Value: strings.Repeat("x", 100), Required: true}}}
	r := &transportRuntime{data: map[string]any{"intentional_background": strings.Repeat("b", 14000)}, bound: 8 << 10}
	_, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, r)
	if typed, ok := err.(*Error); !ok || typed.Code != "context_bound" {
		t.Fatalf("a lowered bound did not refuse the context: %v", err)
	}
}

func TestV2OptionalContextIsAdmittedOnceTheRaisedBoundHasRoomForIt(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: "p", Context: []ContextItem{{Key: "big", Value: strings.Repeat("x", 40000)}}}

	_, defaulted, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}, bound: boundaryBytes})
	if err != nil || defaulted[0].Included {
		t.Fatalf("lower bound admitted the optional item or failed: included=%v error=%v", defaulted[0].Included, err)
	}

	_, raised, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}, bound: 96 << 10})
	if err != nil || !raised[0].Included {
		t.Fatalf("raised bound did not admit the optional item: included=%v error=%v", raised[0].Included, err)
	}
}

func TestTransportAdvanceIsBoundedByTheRuntimeLimit(t *testing.T) {
	t.Parallel()
	exports := map[string]any{"large": strings.Repeat("x", 40000)}

	refused := (&transportRuntime{data: map[string]any{}, bound: boundaryBytes}).advance(exports, nil, nil)
	if typed, ok := refused.(*Error); !ok || typed.Code != "transport_bound" {
		t.Fatalf("lower bound did not refuse the outgoing transport, so this test proves nothing: %v", refused)
	}

	r := &transportRuntime{data: map[string]any{}, bound: 96 << 10}
	if err := r.advance(exports, nil, nil); err != nil || transportBytes(r.data) <= boundaryBytes {
		t.Fatalf("raised bound did not carry a transport beyond the lower bound: error=%v bytes=%d", err, transportBytes(r.data))
	}
}

func v2Size(t *testing.T, step Step, data map[string]any) (int, []Admission) {
	t.Helper()
	messages, admissions, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: 1 << 20})
	if err != nil {
		t.Fatalf("v2Messages: %v", err)
	}
	wire, _ := json.Marshal(messages)
	return len(wire) + transportBytes(data), admissions
}

func TestV2RequiredContextAtExactlyTheBoundIsAdmittedAndOneByteOverIsRefused(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: "p", Context: []ContextItem{{Key: "message", Value: "hello", Required: true}}}
	data := map[string]any{"background": strings.Repeat("b", 500)}
	size, _ := v2Size(t, step, data)

	if _, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: size}); err != nil {
		t.Fatalf("context of exactly %d bytes was refused at a bound of %d: %v", size, size, err)
	}
	_, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: size - 1})
	if typed, ok := err.(*Error); !ok || typed.Code != "context_bound" {
		t.Fatalf("context of %d bytes was admitted at a bound of %d: %v", size, size-1, err)
	}
}

func TestV2OptionalContextAtExactlyTheBoundIsAdmittedAndOneByteOverIsDropped(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: "p", Context: []ContextItem{{Key: "extra", Value: strings.Repeat("x", 300)}}}
	data := map[string]any{"background": strings.Repeat("b", 500)}
	size, admitted := v2Size(t, step, data)
	if !admitted[0].Included {
		t.Fatalf("the optional item was not admitted under a generous bound, so the boundary is not under test")
	}

	_, at, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: size})
	if err != nil || !at[0].Included {
		t.Fatalf("optional context of exactly %d bytes was dropped at a bound of %d: included=%v error=%v", size, size, at[0].Included, err)
	}
	_, over, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data, bound: size - 1})
	if err != nil || over[0].Included {
		t.Fatalf("optional context of %d bytes was admitted at a bound of %d: included=%v error=%v", size, size-1, over[0].Included, err)
	}
}

func TestTransportAdvanceAtExactlyTheBoundIsAcceptedAndOneByteOverIsRefused(t *testing.T) {
	t.Parallel()
	probe := &transportRuntime{data: map[string]any{}, bound: 1 << 20}
	if err := probe.advance(map[string]any{"large": "x"}, nil, nil); err != nil {
		t.Fatalf("advance: %v", err)
	}
	overhead := transportBytes(probe.data) - 1

	for _, bound := range []int{4096, boundaryBytes} {
		exports := map[string]any{"large": strings.Repeat("x", bound-overhead)}
		at := &transportRuntime{data: map[string]any{}, bound: bound}
		if err := at.advance(exports, nil, nil); err != nil || transportBytes(at.data) != bound {
			t.Fatalf("transport of %d bytes at a bound of %d: error=%v bytes=%d", bound, bound, err, transportBytes(at.data))
		}
		over := &transportRuntime{data: map[string]any{}, bound: bound}
		refused := over.advance(map[string]any{"large": strings.Repeat("x", bound-overhead+1)}, nil, nil)
		if typed, ok := refused.(*Error); !ok || typed.Code != "transport_bound" {
			t.Fatalf("transport of %d bytes was accepted at a bound of %d: %v", bound+1, bound, refused)
		}
	}
}
