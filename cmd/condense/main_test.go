package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/condense"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/openaiprofile"
)

const oneRowCorpus = `[
  {"id": "r01", "input": "what does the ruling bind", "subject": 100, "stratum": "labelled",
   "required": [{"node": 200, "hash": "6e353b77ce66521a105fcb7649b7fc9b32716025fa338b48a378ae4341eb04d6", "why": "an answer lacking this would present the convention as house style"}]}
]`

const nodeBody = "A long enough body to condense, stated once and then restated at length so that the condensation has something to remove. It repeats itself deliberately."

type graphRecorder struct {
	mu      sync.Mutex
	patches []string
}

func (g *graphRecorder) record(body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.patches = append(g.patches, body)
}

func (g *graphRecorder) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.patches)
}

func testGraph(t *testing.T, recorder *graphRecorder) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			body, _ := io.ReadAll(r.Body)
			recorder.record(string(body))
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"result":[{"id":200,"type":"documentation","name":"A ruling","contentType":"text/markdown","content":%q}],"total":1}`, nodeBody)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testModel(t *testing.T, text string) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"model":"ai/test-served","choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, text)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func writeCorpus(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "corpus.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the corpus failed: %v", err)
	}
	return path
}

func bootEnv(t *testing.T, graphURL, modelURL string) {
	t.Helper()

	t.Setenv("PROCESSOR_DIVOID_URL", graphURL)
	t.Setenv("PROCESSOR_DIVOID_KEY", "a-key")
	t.Setenv("PROCESSOR_MODEL_URL", modelURL)
	t.Setenv("PROCESSOR_MODEL_ID", "ai/test-requested")
}

func runCondense(t *testing.T, args ...string) (int, condense.Result, string) {
	t.Helper()

	var machine, human strings.Builder
	code := run(args, &machine, &human)

	var result condense.Result
	if machine.Len() > 0 {
		if err := json.Unmarshal([]byte(machine.String()), &result); err != nil {
			t.Fatalf("the machine output did not decode: %v\n%s", err, machine.String())
		}
	}
	return code, result, human.String()
}

func TestThePassCondensesTheCorpusRequiredNodeAndWritesItAsAJSONPatch(t *testing.T) {
	recorder := &graphRecorder{}
	bootEnv(t, testGraph(t, recorder).URL, testModel(t, "The ruling binds Go on this repo.").URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, result, _ := runCondense(t, "-corpus", corpus)

	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	if len(result.Provenance) != 1 || result.Provenance[0].Node != 200 {
		t.Fatalf("want one provenance row for node 200, got %+v", result.Provenance)
	}
	if recorder.count() != 1 {
		t.Fatalf("want exactly one substance write, got %d", recorder.count())
	}
	if !strings.Contains(recorder.patches[0], `"/substance"`) {
		t.Fatalf("want the write to target /substance, got %s", recorder.patches[0])
	}
}

func TestThePassReportsTheModelTheEndpointServedRatherThanTheOneConfigured(t *testing.T) {
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, testModel(t, "The ruling binds Go on this repo.").URL)
	corpus := writeCorpus(t, oneRowCorpus)

	_, result, human := runCondense(t, "-corpus", corpus)

	if result.Provenance[0].Model != "ai/test-served" {
		t.Fatalf("want the served model recorded, got %q", result.Provenance[0].Model)
	}
	if !strings.Contains(human, "ai/test-served") {
		t.Fatalf("want the served model in the report, got:\n%s", human)
	}
}

func TestTheAuditBundleReachesTheHumanChannelWithTheCorpusReasonInIt(t *testing.T) {
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, testModel(t, "The ruling binds Go on this repo.").URL)
	corpus := writeCorpus(t, oneRowCorpus)

	_, _, human := runCondense(t, "-corpus", corpus)

	if !strings.Contains(human, "an answer lacking this would present the convention as house style") {
		t.Fatalf("want the pre-registered reason in the bundle, got:\n%s", human)
	}
	if !strings.Contains(human, "The ruling binds Go on this repo.") {
		t.Fatalf("want the generated substance in the bundle, got:\n%s", human)
	}
}

func TestADryRunWritesNothingToTheGraphButStillReportsTheRatio(t *testing.T) {
	recorder := &graphRecorder{}
	bootEnv(t, testGraph(t, recorder).URL, testModel(t, "The ruling binds Go on this repo.").URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, result, _ := runCondense(t, "-corpus", corpus, "-dry-run")

	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	if recorder.count() != 0 {
		t.Fatalf("a dry run must issue no write, got %d", recorder.count())
	}
	if result.Ratio.Count != 1 {
		t.Fatalf("a dry run must still report the ratio, got %+v", result.Ratio)
	}
}

func TestAnExplicitIdListIsAcceptedInsteadOfACorpus(t *testing.T) {
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, testModel(t, "The ruling binds Go on this repo.").URL)

	code, result, _ := runCondense(t, "-ids", "200")

	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	if len(result.Audit) != 0 {
		t.Fatalf("an explicit id carries no pre-registered reason, so it produces no audit entry, got %d", len(result.Audit))
	}
}

func TestNeitherTargetFlagAndBothTargetFlagsAreEachRejectedAsUsage(t *testing.T) {
	corpus := writeCorpus(t, oneRowCorpus)

	if code, _, _ := runCondense(t); code != exitUsage {
		t.Fatalf("want exit %d when no target is named, got %d", exitUsage, code)
	}
	if code, _, _ := runCondense(t, "-corpus", corpus, "-ids", "200"); code != exitUsage {
		t.Fatalf("want exit %d when both targets are named, got %d", exitUsage, code)
	}
}

func TestAnIdListThatIsNotNumericIsRejectedAsUsage(t *testing.T) {
	if code, _, _ := runCondense(t, "-ids", "200,notanid"); code != exitUsage {
		t.Fatalf("want exit %d for a malformed id list, got %d", exitUsage, code)
	}
}

func TestAModelFailureLeavesTheGraphUntouchedAndExitsNonZero(t *testing.T) {
	recorder := &graphRecorder{}
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failing.Close)

	bootEnv(t, testGraph(t, recorder).URL, failing.URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, result, _ := runCondense(t, "-corpus", corpus)

	if code != exitError {
		t.Fatalf("want exit %d when every call failed, got %d", exitError, code)
	}
	if recorder.count() != 0 {
		t.Fatalf("a failed model call must produce no write, got %d", recorder.count())
	}
	if result.OperationalFailures() != 1 {
		t.Fatalf("want one operational failure, got %d", result.OperationalFailures())
	}
}

func TestAPreambleCondensationIsARuleSkipAndStillExitsZero(t *testing.T) {
	recorder := &graphRecorder{}
	bootEnv(t, testGraph(t, recorder).URL, testModel(t, "Here is the condensation you asked for, set out below.").URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, result, _ := runCondense(t, "-corpus", corpus)

	if code != 0 {
		t.Fatalf("a rule skip is not an operational failure and must exit 0, got %d", code)
	}
	if recorder.count() != 0 {
		t.Fatalf("want no write, got %d", recorder.count())
	}
	if len(result.Skipped) != 1 {
		t.Fatalf("want one skip, got %+v", result.Skipped)
	}
}

func TestBootConfigurationThatNamesTheGraphApiPathIsRejectedBeforeAnythingIsWritten(t *testing.T) {
	recorder := &graphRecorder{}
	graph := testGraph(t, recorder)
	bootEnv(t, graph.URL+"/api", testModel(t, "a condensation").URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, _, _ := runCondense(t, "-corpus", corpus)

	if code != exitError {
		t.Fatalf("want exit %d for a graph url carrying the api path, got %d", exitError, code)
	}
	if recorder.count() != 0 {
		t.Fatalf("want no write, got %d", recorder.count())
	}
}

const (
	openAICompatCondensation = `{"model":"ai/test-served","choices":[{"message":{"content":"The ruling binds Go on this repo."},"finish_reason":"stop"}]}`
	ollamaCondensation       = `{"model":"ai/test-served","message":{"content":"The ruling binds Go on this repo."},"done":true,"done_reason":"stop"}`
)

type modelCall struct {
	mu   sync.Mutex
	path string
	body string
}

func (c *modelCall) record(path, body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.path, c.body = path, body
}

func (c *modelCall) read() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.path, c.body
}

func recordingModel(t *testing.T, response string) (*httptest.Server, *modelCall) {
	t.Helper()

	captured := &modelCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		captured.record(r.URL.Path, string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv, captured
}

func TestTheOllamaProtocolReachesTheNativeAdapterAndSuppressesItsReasoningStream(t *testing.T) {
	t.Setenv("PROCESSOR_MODEL_PROTOCOL", "ollama")
	model, captured := recordingModel(t, ollamaCondensation)
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, model.URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, result, _ := runCondense(t, "-corpus", corpus, "-dry-run")

	path, body := captured.read()
	if path != "/api/chat" {
		t.Fatalf("want the native chat route, got %q", path)
	}
	if !strings.Contains(body, `"think":false`) {
		t.Fatalf("want the native call to switch thinking off, got %s", body)
	}
	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	if len(result.Provenance) != 1 {
		t.Fatalf("want the native adapter to complete one condensation, got skips %+v", result.Skipped)
	}
	if result.Provenance[0].Model != "ai/test-served" {
		t.Fatalf("want the served model carried out of the native adapter, got %q", result.Provenance[0].Model)
	}
	if result.Provenance[0].Sampling.MaxTokens != 0 || strings.Contains(body, "num_predict") {
		t.Fatalf("want no output limit sent by the native adapter, got %d in %s", result.Provenance[0].Sampling.MaxTokens, body)
	}
}

func TestAnAbsentProtocolVariableStillReachesTheOpenAICompatibleAdapterAndSendsNoThinkKey(t *testing.T) {
	model, captured := recordingModel(t, openAICompatCondensation)
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, model.URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, result, _ := runCondense(t, "-corpus", corpus, "-dry-run")

	path, body := captured.read()
	if path != "/chat/completions" {
		t.Fatalf("want the chat-completions route, got %q", path)
	}
	if strings.Contains(body, "think") {
		t.Fatalf("the OpenAI-compatible protocol has no think parameter, got %s", body)
	}
	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	if len(result.Provenance) != 1 {
		t.Fatalf("want the default adapter to complete one condensation, got skips %+v", result.Skipped)
	}
	if result.Provenance[0].Model != "ai/test-served" {
		t.Fatalf("want the served model carried out of the default adapter, got %q", result.Provenance[0].Model)
	}
	if result.Provenance[0].Sampling.MaxTokens != 0 || strings.Contains(body, "max_tokens") {
		t.Fatalf("want no output limit sent by the default adapter, got %d in %s", result.Provenance[0].Sampling.MaxTokens, body)
	}
}

func TestAPassThatCondensedNothingBecauseItsOutputBudgetRanOutExitsNonZero(t *testing.T) {
	recorder := &graphRecorder{}
	truncating := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"ai/test-served","choices":[{"message":{"content":"The ruling"},"finish_reason":"length"}]}`)
	}))
	t.Cleanup(truncating.Close)

	bootEnv(t, testGraph(t, recorder).URL, truncating.URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, result, human := runCondense(t, "-corpus", corpus)

	if code != exitError {
		t.Fatalf("want exit %d when the pass produced nothing, got %d", exitError, code)
	}
	if recorder.count() != 0 {
		t.Fatalf("a truncated condensation must produce no write, got %d", recorder.count())
	}
	if result.OperationalFailures() != 1 {
		t.Fatalf("want one operational failure, got %d", result.OperationalFailures())
	}
	if !strings.Contains(human, "operational failures 1") {
		t.Fatalf("want the report to say the pass failed, got:\n%s", human)
	}
}

type countingTransport struct {
	mu    sync.Mutex
	calls int
}

func (t *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.calls++
	t.mu.Unlock()
	return http.DefaultTransport.RoundTrip(r)
}

func (t *countingTransport) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

func TestEachProtocolsAdapterCarriesItsCallOnTheHTTPClientThePassBoundsRatherThanOneOfItsOwn(t *testing.T) {
	responses := map[string]string{
		boot.ProtocolOpenAICompat: openAICompatCondensation,
		boot.ProtocolOllama:       ollamaCondensation,
	}

	for protocol, response := range responses {
		endpoint, _ := recordingModel(t, response)
		transport := &countingTransport{}

		model, err := newModel(boot.ModelConfig{Protocol: protocol, URL: endpoint.URL, ID: "ai/test-requested"},
			loop.Sampling{}, &http.Client{Transport: transport})
		if err != nil {
			t.Fatalf("protocol %q: building the adapter failed: %v", protocol, err)
		}

		if _, err := model.Condense(context.Background(), "condense this", 2048); err != nil {
			t.Fatalf("protocol %q: the condensation call failed: %v", protocol, err)
		}
		if transport.count() != 1 {
			t.Fatalf("protocol %q: want the call carried on the client the pass supplied, got %d requests through it", protocol, transport.count())
		}
	}
}

func TestBootStatesTheSuppressionControlInForceForTheProtocolThePassWillUse(t *testing.T) {
	model, _ := recordingModel(t, openAICompatCondensation)
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, model.URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, _, human := runCondense(t, "-corpus", corpus, "-dry-run")

	if code != 0 {
		t.Fatalf("want exit 0, got %d\n%s", code, human)
	}
	if !strings.Contains(human, "reasoning_effort=none") {
		t.Fatalf("the pass states no suppression control at boot, so an operator cannot tell whether its model calls suppress reasoning; log=%s", human)
	}
	if !strings.Contains(human, "path=condensation") {
		t.Fatalf("the stated control does not name the call path it governs; log=%s", human)
	}
}

func TestBootStatesTheNativeSuppressionControlWhenTheNativeProtocolIsConfigured(t *testing.T) {
	t.Setenv("PROCESSOR_MODEL_PROTOCOL", "ollama")
	model, _ := recordingModel(t, ollamaCondensation)
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, model.URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, _, human := runCondense(t, "-corpus", corpus, "-dry-run")

	if code != 0 {
		t.Fatalf("want exit 0, got %d\n%s", code, human)
	}
	if !strings.Contains(human, "think=false") {
		t.Fatalf("the pass states the wrong protocol's suppression control at boot; log=%s", human)
	}
}

func TestAConfiguredCondenseModelIsTheOneThePassCondensesOnNotTheJudgementModel(t *testing.T) {
	judgement, judgementCalls := recordingModel(t, openAICompatCondensation)
	condenser, condenserCalls := recordingModel(t, openAICompatCondensation)
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, judgement.URL)
	t.Setenv("PROCESSOR_CONDENSE_MODEL_URL", condenser.URL)
	t.Setenv("PROCESSOR_CONDENSE_MODEL_ID", "ai/test-condenser")
	t.Setenv("PROCESSOR_CONDENSE_MODEL_TEMPERATURE", "0.73")
	t.Setenv("PROCESSOR_MODEL_TEMPERATURE", "0.11")
	corpus := writeCorpus(t, oneRowCorpus)

	code, _, human := runCondense(t, "-corpus", corpus, "-dry-run")

	if code != 0 {
		t.Fatalf("want exit 0, got %d\n%s", code, human)
	}
	path, condenserBody := condenserCalls.read()
	if path == "" {
		t.Fatalf("the configured condense model received no call, so the pass ignored PROCESSOR_CONDENSE_MODEL_*; log=%s", human)
	}
	if !strings.Contains(condenserBody, `"temperature":0.73`) {
		t.Fatalf("the condense request does not carry the condense model's temperature 0.73, so its sampling was taken from another configuration; body=%s", condenserBody)
	}
	if path, _ := judgementCalls.read(); path != "" {
		t.Fatalf("the judgement model received a call to %q although a condense model is configured; log=%s", path, human)
	}
	if strings.Contains(human, "the fill runs on the judgement model's configuration") {
		t.Fatalf("the pass announces the judgement fallback although a condense model is configured; log=%s", human)
	}
}

func TestWithNoCondenseModelThePassCondensesOnTheJudgementModelAndSaysSoExactlyOnce(t *testing.T) {
	judgement, judgementCalls := recordingModel(t, openAICompatCondensation)
	bootEnv(t, testGraph(t, &graphRecorder{}).URL, judgement.URL)
	corpus := writeCorpus(t, oneRowCorpus)

	code, _, human := runCondense(t, "-corpus", corpus, "-dry-run")

	if code != 0 {
		t.Fatalf("want exit 0, got %d\n%s", code, human)
	}
	if path, _ := judgementCalls.read(); path == "" {
		t.Fatalf("the judgement model received no call, so the pass did not fall back to it; log=%s", human)
	}
	if got := strings.Count(human, "the fill runs on the judgement model's configuration"); got != 1 {
		t.Fatalf("the fallback notice appears %d times, want exactly once; log=%s", got, human)
	}
	for _, phrase := range []string{"a capable condense model is strongly recommended", "nothing checks a substance", "a written substance stays until the node's content changes"} {
		if !strings.Contains(human, phrase) {
			t.Fatalf("the pass's fallback notice does not carry %q; log=%s", phrase, human)
		}
	}
}

func condensationLine(t *testing.T, human string) string {
	t.Helper()

	for _, line := range strings.Split(human, "\n") {
		if strings.Contains(line, "path=condensation") {
			return line
		}
	}
	t.Fatalf("the pass states no suppression control for the condensation path; log=%s", human)
	return ""
}

func TestBootStatesTheCondenseModelsControlWhenItsProtocolDiffersFromTheJudgementModels(t *testing.T) {
	cases := []struct {
		name                 string
		judgement, condenser string
		condenserResponse    string
		want, notWant        string
	}{
		{"native condenser, compatible judgement model", "openai-compat", "ollama", ollamaCondensation, "think=false", "reasoning_effort=none"},
		{"compatible condenser, native judgement model", "ollama", "openai-compat", openAICompatCondensation, "reasoning_effort=none", "think=false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			judgement, _ := recordingModel(t, openAICompatCondensation)
			condenser, _ := recordingModel(t, tc.condenserResponse)
			bootEnv(t, testGraph(t, &graphRecorder{}).URL, judgement.URL)
			t.Setenv("PROCESSOR_MODEL_PROTOCOL", tc.judgement)
			t.Setenv("PROCESSOR_CONDENSE_MODEL_URL", condenser.URL)
			t.Setenv("PROCESSOR_CONDENSE_MODEL_ID", "ai/test-condenser")
			t.Setenv("PROCESSOR_CONDENSE_MODEL_PROTOCOL", tc.condenser)
			corpus := writeCorpus(t, oneRowCorpus)

			code, _, human := runCondense(t, "-corpus", corpus, "-dry-run")

			if code != 0 {
				t.Fatalf("want exit 0, got %d\n%s", code, human)
			}
			line := condensationLine(t, human)
			if !strings.Contains(line, tc.want) || strings.Contains(line, tc.notWant) {
				t.Fatalf("the condensation path states %q, want the condense model's %q and not %q; line=%s", line, tc.want, tc.notWant, line)
			}
		})
	}
}

func TestCondenseBinaryUsesOpenAIProfileOnItsSuppliedTransport(t *testing.T) {
	profile, err := openaiprofile.Parse(`{"version":1,"auth":"none","metadata":{"label":"standalone-fill"}}`)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("bad request")
			return
		}
		if body["metadata"].(map[string]any)["label"] != "standalone-fill" || body["stream"] != false || body["reasoning_effort"] != nil {
			t.Error("standalone condense dropped profile")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"condensed"},"finish_reason":"stop"}]}`))
	}))
	defer endpoint.Close()
	transport := &countingTransport{}
	m, err := newModel(boot.ModelConfig{Protocol: boot.ProtocolOpenAICompat, URL: endpoint.URL, ID: "opaque", OpenAIProfile: profile}, loop.Sampling{}, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	result, err := m.Condense(context.Background(), "prompt", 9)
	if err != nil || result.Text != "condensed" || transport.count() != 1 {
		t.Fatalf("condense wiring: %+v %v", result, err)
	}
}
