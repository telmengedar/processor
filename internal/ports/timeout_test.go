package ports

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/loop"
)

var protocols = []string{boot.ProtocolOpenAICompat, boot.ProtocolOllama}

func judgeAgainst(t *testing.T, protocol string, timeout time.Duration, handler http.HandlerFunc) (time.Duration, error) {
	t.Helper()
	upstream := httptest.NewServer(handler)
	defer upstream.Close()
	model, err := Model(boot.ModelConfig{Protocol: protocol, URL: upstream.URL, ID: "m"}, loop.Sampling{}, timeout)
	if err != nil {
		t.Fatalf("Model: %v", err)
	}
	started := time.Now()
	_, err = model.Judge(context.Background(), loop.JudgeInput{})
	return time.Since(started), err
}

func TestAModelCallKeepsTheAdaptersFiveMinuteBoundWhereNoTimeoutIsConfigured(t *testing.T) {
	t.Parallel()

	for _, protocol := range protocols {
		_, err := judgeAgainst(t, protocol, 0, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
		if err == nil || !strings.Contains(err.Error(), "client bound 5m0s") {
			t.Fatalf("%s: err = %v, want the failure to report the default client bound 5m0s", protocol, err)
		}
	}
}

func TestAConfiguredTimeoutCutsAModelCallThatOutlastsIt(t *testing.T) {
	t.Parallel()

	for _, protocol := range protocols {
		elapsed, err := judgeAgainst(t, protocol, 50*time.Millisecond, func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		})
		if err == nil || !strings.Contains(err.Error(), "client bound 50ms") {
			t.Fatalf("%s: err = %v, want the call cut and the configured bound reported", protocol, err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("%s: the call ran %v, so the configured timeout did not cut it", protocol, elapsed)
		}
	}
}

func TestAConfiguredTimeoutReplacesTheClientBoundTheAffordabilityReportPrices(t *testing.T) {
	t.Parallel()

	const modelTimeout = 7 * time.Second

	_, defaulted, err := Affordability(boot.ProtocolOllama, boot.FloorsConfig{}, 10*time.Minute, 0)
	if err != nil {
		t.Fatalf("Affordability: %v", err)
	}
	_, overridden, err := Affordability(boot.ProtocolOllama, boot.FloorsConfig{}, 10*time.Minute, modelTimeout)
	if err != nil {
		t.Fatalf("Affordability: %v", err)
	}
	for i, site := range overridden {
		if site.Name == loop.SiteJudgement && site.Bound != modelTimeout {
			t.Fatalf("judgement bound = %v, want the configured %v", site.Bound, modelTimeout)
		}
		if site.Name == loop.SiteJudgement && defaulted[i].Bound == modelTimeout {
			t.Fatalf("the default judgement bound already equals %v, so this test proves nothing", modelTimeout)
		}
	}
}
