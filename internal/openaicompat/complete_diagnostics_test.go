package openaicompat

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

func TestCompleteCarriesReasoningFinishReasonAndSentTemperature(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":null,"reasoning":"reasoned at length"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	configured, chosen := 0.2, 0.7
	for _, tc := range []struct {
		name     string
		sampling loop.Sampling
		request  *float64
		want     *float64
	}{
		{"configured", loop.Sampling{Temperature: &configured}, nil, &configured},
		{"per call", loop.Sampling{Temperature: &configured}, &chosen, &chosen},
		{"none sent", loop.Sampling{}, nil, nil},
	} {
		result, err := NewClient(srv.URL, "model", "", tc.sampling, srv.Client()).Complete(context.Background(), completion.Request{Temperature: tc.request})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if result.Thinking != completion.BoolThinking(false) || result.Reasoning != "reasoned at length" || result.FinishReason != "stop" || result.Text != "" {
			t.Errorf("%s: result = %+v", tc.name, result)
		}
		if (result.Temperature == nil) != (tc.want == nil) || (tc.want != nil && *result.Temperature != *tc.want) {
			t.Errorf("%s: temperature = %v, want %v", tc.name, result.Temperature, tc.want)
		}
	}
}
