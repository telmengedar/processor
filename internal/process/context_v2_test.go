package process

import (
	"strings"
	"testing"
)

func TestV2IncomingTransportAndRenderedContextShareBound(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: strings.Repeat("{{context.message}}", 200), Context: []ContextItem{{Key: "message", Value: strings.Repeat("x", 100), Required: true}}}
	r := &transportRuntime{data: map[string]any{"intentional_background": strings.Repeat("b", 14000)}}
	messages, _, _, err := v2Messages(step, nil, nil, &Snapshot{}, r)
	typed, ok := err.(*Error)
	if !ok || typed.Code != "context_bound" || len(messages) != 0 {
		t.Fatalf("combined context exceeded32768 without rejection: error=%v messages=%d", err, len(messages))
	}
}

func TestTheDefaultContextCeilingIs32KiB(t *testing.T) {
	t.Parallel()
	if MaxContextBytes != 32768 {
		t.Fatalf("MaxContextBytes = %d, want 32768: an absent override must leave the canonical deployment's ceiling unchanged", MaxContextBytes)
	}
	if got := (&transportRuntime{}).limit(); got != MaxContextBytes {
		t.Fatalf("limit() of a runtime with no override = %d, want %d", got, MaxContextBytes)
	}
}

func TestV2RaisedBoundAdmitsTheContextTheDefaultBoundRefuses(t *testing.T) {
	t.Parallel()
	step := Step{Prompt: strings.Repeat("{{context.message}}", 200), Context: []ContextItem{{Key: "message", Value: strings.Repeat("x", 100), Required: true}}}
	data := map[string]any{"intentional_background": strings.Repeat("b", 14000)}

	_, _, _, refused := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: data})
	if typed, ok := refused.(*Error); !ok || typed.Code != "context_bound" {
		t.Fatalf("default bound did not refuse the context, so this test proves nothing: %v", refused)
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

	_, defaulted, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}})
	if err != nil || defaulted[0].Included {
		t.Fatalf("default bound admitted the optional item or failed: included=%v error=%v", defaulted[0].Included, err)
	}

	_, raised, _, err := v2Messages(step, nil, nil, &Snapshot{}, &transportRuntime{data: map[string]any{}, bound: 96 << 10})
	if err != nil || !raised[0].Included {
		t.Fatalf("raised bound did not admit the optional item: included=%v error=%v", raised[0].Included, err)
	}
}

func TestTransportAdvanceIsBoundedByTheRuntimeLimit(t *testing.T) {
	t.Parallel()
	exports := map[string]any{"large": strings.Repeat("x", 40000)}

	refused := (&transportRuntime{data: map[string]any{}}).advance(exports, nil, nil)
	if typed, ok := refused.(*Error); !ok || typed.Code != "transport_bound" {
		t.Fatalf("default bound did not refuse the outgoing transport, so this test proves nothing: %v", refused)
	}

	r := &transportRuntime{data: map[string]any{}, bound: 96 << 10}
	if err := r.advance(exports, nil, nil); err != nil || transportBytes(r.data) <= MaxContextBytes {
		t.Fatalf("raised bound did not carry a transport beyond the default: error=%v bytes=%d", err, transportBytes(r.data))
	}
}
