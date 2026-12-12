package boot

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode"
)

func quoted(s string) string {
	return fmt.Sprintf("%q", s)
}

func fixedLookup(values map[string]string) lookupFunc {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func validEnv(overrides map[string]string) map[string]string {
	env := map[string]string{
		"PROCESSOR_DIVOID_URL": "https://graph.example",
		"PROCESSOR_DIVOID_KEY": "test-key-12345",
		"PROCESSOR_MODEL_URL":  "https://model.example/v1",
		"PROCESSOR_MODEL_ID":   "test-model-id",
	}
	for k, v := range overrides {
		env[k] = v
	}
	return env
}

func TestLoadHTTPAddrDefaultsWhenAbsent(t *testing.T) {
	t.Parallel()

	addr, err := loadHTTPAddr(fixedLookup(validEnv(nil)))
	if err != nil {
		t.Fatalf("loadHTTPAddr: %v", err)
	}
	const want = "127.0.0.1:8080"
	if addr != want {
		t.Fatalf("httpAddr = %q, want %q", addr, want)
	}
}

func TestLoadHTTPAddrUsesItVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	const want = "0.0.0.0:9090"
	env := validEnv(map[string]string{"PROCESSOR_HTTP_ADDR": want})

	addr, err := loadHTTPAddr(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadHTTPAddr: %v", err)
	}
	if addr != want {
		t.Fatalf("httpAddr = %q, want %q", addr, want)
	}
}

func TestLoadHTTPAddrErrorsWhenPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_HTTP_ADDR": ""})

	_, err := loadHTTPAddr(fixedLookup(env))
	if err == nil {
		t.Fatal("loadHTTPAddr returned nil error for an empty PROCESSOR_HTTP_ADDR, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_HTTP_ADDR") {
		t.Fatalf("error = %q, want it to name PROCESSOR_HTTP_ADDR", err.Error())
	}
}

func TestLoadGraphErrorsWhenDivoidURLAbsent(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)
	delete(env, "PROCESSOR_DIVOID_URL")

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error with PROCESSOR_DIVOID_URL absent, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_DIVOID_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_DIVOID_URL", err.Error())
	}
}

func TestLoadGraphErrorsWhenDivoidURLPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": ""})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error for an empty PROCESSOR_DIVOID_URL, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_DIVOID_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_DIVOID_URL", err.Error())
	}
}

func TestLoadGraphUsesDivoidURLVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	const want = "https://custom.graph.internal"
	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": want})

	cfg, err := loadGraph(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadGraph: %v", err)
	}
	if cfg.URL != want {
		t.Fatalf("divoidURL = %q, want %q", cfg.URL, want)
	}
}

func TestLoadGraphRejectsDivoidURLWhosePathEndsInAPI(t *testing.T) {
	t.Parallel()

	const bad = "https://graph.example/api"
	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": bad})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatalf("loadGraph returned nil error for %q, want an error naming the /api trap", bad)
	}
	if !strings.Contains(err.Error(), "PROCESSOR_DIVOID_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_DIVOID_URL", err.Error())
	}
	if !strings.Contains(err.Error(), quoted(bad)) {
		t.Fatalf("error = %q, want it to name the supplied value %s", err.Error(), quoted(bad))
	}
}

func TestLoadGraphRejectAPIBaseErrorNamesTheDoubledPathThatWouldActuallyBeRequested(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": "https://graph.example/api"})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error, want an error naming the doubled path")
	}
	const doubled = "https://graph.example/api/api/nodes"
	if !strings.Contains(err.Error(), quoted(doubled)) {
		t.Fatalf("error = %q, want it to name the doubled path %s that would actually be requested", err.Error(), quoted(doubled))
	}
}

func TestLoadGraphRejectsDivoidURLWhosePathEndsInAPIWithTrailingSlash(t *testing.T) {
	t.Parallel()

	const bad = "https://graph.example/api/"
	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": bad})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatalf("loadGraph returned nil error for %q, want an error naming the /api trap", bad)
	}
	if !strings.Contains(err.Error(), "PROCESSOR_DIVOID_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_DIVOID_URL", err.Error())
	}
}

func TestLoadGraphRejectsDivoidURLThatAlreadyContainsAPINodes(t *testing.T) {
	t.Parallel()

	const bad = "https://graph.example/api/nodes"
	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": bad})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatalf("loadGraph returned nil error for %q, want an error naming the /api/nodes trap", bad)
	}
	if !strings.Contains(err.Error(), "PROCESSOR_DIVOID_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_DIVOID_URL", err.Error())
	}
	const suggestion = "https://graph.example"
	if !strings.Contains(err.Error(), quoted(suggestion)) {
		t.Fatalf("error = %q, want it to suggest the corrected value %s", err.Error(), quoted(suggestion))
	}
}

func TestLoadGraphRejectAPIBaseTrimsTheFullAPINodesTailNotJustTheConstantSuffix(t *testing.T) {
	t.Parallel()

	const bad = "https://graph.example/api/nodes/123"
	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": bad})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatalf("loadGraph returned nil error for %q, want an error naming the /api/nodes trap", bad)
	}
	const suggestion = "https://graph.example"
	if !strings.Contains(err.Error(), quoted(suggestion)) {
		t.Fatalf("error = %q, want it to suggest the corrected value %s, not the rejected value unchanged", err.Error(), quoted(suggestion))
	}
}

func TestLoadGraphRejectAPIBaseErrorSuggestsTheOriginWithTheSuffixStripped(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": "https://graph.example/api"})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error, want an error suggesting the corrected value")
	}
	const suggestion = "https://graph.example"
	if !strings.Contains(err.Error(), quoted(suggestion)) {
		t.Fatalf("error = %q, want it to suggest the corrected value %s", err.Error(), quoted(suggestion))
	}
}

func TestLoadGraphRejectAPIBaseErrorSuggestsTheOriginWithAMountedPathPreserved(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": "https://graph.example/divoid/api"})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error, want an error suggesting the corrected value")
	}
	const suggestion = "https://graph.example/divoid"
	if !strings.Contains(err.Error(), quoted(suggestion)) {
		t.Fatalf("error = %q, want it to suggest the corrected value %s, preserving the /divoid mount", err.Error(), quoted(suggestion))
	}
}

func TestLoadGraphRejectAPIBaseDoesNotRejectAHostThatMerelyContainsAPI(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"https://api.example.com",
		"https://graph.example/graph-api",
		"https://graph.example/apis",
	} {
		env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": want})

		cfg, err := loadGraph(fixedLookup(env))
		if err != nil {
			t.Fatalf("loadGraph(%q): %v, want no error — it does not literally end in the /api segment", want, err)
		}
		if cfg.URL != want {
			t.Fatalf("divoidURL = %q, want %q", cfg.URL, want)
		}
	}
}

func TestLoadGraphAcceptsLegitimateDivoidURLShapes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		url  string
	}{
		{"bare origin", "https://graph.example"},
		{"trailing slash", "https://graph.example/"},
		{"explicit port", "https://graph.example:8443"},
		{"http scheme", "http://graph.internal"},
		{"non-api path prefix", "https://graph.example/graph"},
		{"localhost with port and path prefix", "http://localhost:9000/graph"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": tc.url})

			cfg, err := loadGraph(fixedLookup(env))
			if err != nil {
				t.Fatalf("loadGraph(%q): %v, want a legitimate origin to be accepted", tc.url, err)
			}
			if cfg.URL != tc.url {
				t.Fatalf("divoidURL = %q, want %q (used verbatim)", cfg.URL, tc.url)
			}
		})
	}
}

func spaceRunes(t *testing.T) []rune {
	t.Helper()

	var runes []rune
	for r := rune(0); r <= 0x3000; r++ {
		if unicode.IsSpace(r) {
			runes = append(runes, r)
		}
	}
	if len(runes) < 25 {
		t.Fatalf("unicode.IsSpace accepts %d runes up to U+3000, want the 25 that reach the non-ASCII tier", len(runes))
	}
	return runes
}

func assertPaddingRejected(t *testing.T, err error, key, credential string) {
	t.Helper()

	if err == nil {
		t.Fatalf("loader returned nil error for a padded %s, want it refused", key)
	}
	if !strings.Contains(err.Error(), key) {
		t.Fatalf("error = %q, want it to name %s", err.Error(), key)
	}
	if !strings.Contains(err.Error(), "whitespace") {
		t.Fatalf("error = %q, want it to say whitespace is the problem", err.Error())
	}
	if strings.Contains(err.Error(), credential) {
		t.Fatalf("error = %q, must not contain the credential %q", err.Error(), credential)
	}
}

func TestLoadGraphRejectsADivoidURLPaddedWithAnyWhitespaceRune(t *testing.T) {
	t.Parallel()

	const credential = "s3cr3t"
	for _, base := range []string{"http://alice:" + credential + "@graph.example/v1", "https://graph.example/api"} {
		for _, r := range spaceRunes(t) {
			for name, padded := range map[string]string{"leading": string(r) + base, "trailing": base + string(r)} {
				env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": padded})

				_, err := loadGraph(fixedLookup(env))

				t.Run(fmt.Sprintf("%s U+%04X %s", name, r, base), func(t *testing.T) {
					assertPaddingRejected(t, err, "PROCESSOR_DIVOID_URL", credential)
				})
			}
		}
	}
}

func TestLoadGraphReportsPaddingBeforeTheAPITrapOnAPaddedAPINodesURL(t *testing.T) {
	t.Parallel()

	const credential = "s3cr3t"
	const base = "https://alice:" + credential + "@graph.example/api/nodes"
	for _, padded := range []string{base + " ", base + "\u00a0", base + "\u3000"} {
		if rejectAPIBase(padded) == nil {
			t.Fatalf("%q does not trip the /api trap on its own, so this case cannot tell the two checks apart", padded)
		}

		env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": padded})

		_, err := loadGraph(fixedLookup(env))

		assertPaddingRejected(t, err, "PROCESSOR_DIVOID_URL", credential)
	}
}

func TestLoadModelRejectsAModelURLPaddedWithAnyWhitespaceRune(t *testing.T) {
	t.Parallel()

	const credential = "s3cr3t"
	const base = "http://alice:" + credential + "@model.example/v1"
	for _, r := range spaceRunes(t) {
		for name, padded := range map[string]string{"leading": string(r) + base, "trailing": base + string(r)} {
			env := validEnv(map[string]string{"PROCESSOR_MODEL_URL": padded})

			_, err := loadModel(fixedLookup(env))

			t.Run(fmt.Sprintf("%s U+%04X", name, r), func(t *testing.T) {
				assertPaddingRejected(t, err, "PROCESSOR_MODEL_URL", credential)
			})
		}
	}
}

func TestLoadCondenseModelRejectsAURLPaddedWithAnyWhitespaceRune(t *testing.T) {
	t.Parallel()

	const credential = "s3cr3t"
	const base = "http://alice:" + credential + "@condense.example/v1"
	for _, r := range spaceRunes(t) {
		for name, padded := range map[string]string{"leading": string(r) + base, "trailing": base + string(r)} {
			env := validEnv(map[string]string{"PROCESSOR_CONDENSE_MODEL_URL": padded, "PROCESSOR_CONDENSE_MODEL_ID": "condense-id"})

			_, configured, err := loadCondenseModel(fixedLookup(env))

			t.Run(fmt.Sprintf("%s U+%04X", name, r), func(t *testing.T) {
				if configured {
					t.Fatal("a padded condense URL reported configured")
				}
				assertPaddingRejected(t, err, "PROCESSOR_CONDENSE_MODEL_URL", credential)
			})
		}
	}
}

func TestLoadersKeepAnUnpaddedURLVerbatim(t *testing.T) {
	t.Parallel()

	const credentialed = "http://alice:s3cr3t@host.example:8080/v1"
	env := validEnv(map[string]string{
		"PROCESSOR_DIVOID_URL":         credentialed,
		"PROCESSOR_MODEL_URL":          credentialed,
		"PROCESSOR_CONDENSE_MODEL_URL": credentialed,
		"PROCESSOR_CONDENSE_MODEL_ID":  "condense-id",
	})

	graph, err := loadGraph(fixedLookup(env))
	if err != nil || graph.URL != credentialed {
		t.Fatalf("loadGraph = %q, %v, want the value verbatim", graph.URL, err)
	}
	model, err := loadModel(fixedLookup(env))
	if err != nil || model.URL != credentialed {
		t.Fatalf("loadModel = %q, %v, want the value verbatim", model.URL, err)
	}
	condense, configured, err := loadCondenseModel(fixedLookup(env))
	if err != nil || !configured || condense.URL != credentialed {
		t.Fatalf("loadCondenseModel = %q, %v, %v, want the value verbatim", condense.URL, configured, err)
	}
}

func TestLoadGraphAcceptsADivoidURLWithNoSchemeEvenThoughItsPathEndsInAPI(t *testing.T) {
	t.Parallel()

	const want = "divoid.mamgo.io/api"
	env := validEnv(map[string]string{"PROCESSOR_DIVOID_URL": want})

	cfg, err := loadGraph(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadGraph(%q): %v, want no error — a scheme-less value is accepted by design, not validated", want, err)
	}
	if cfg.URL != want {
		t.Fatalf("divoidURL = %q, want %q (used verbatim)", cfg.URL, want)
	}
}

func TestLoadGraphRejectAPIBaseErrorOmitsAUserinfoPasswordFromEveryRendering(t *testing.T) {
	t.Parallel()

	const password = "hunter2"
	env := validEnv(map[string]string{
		"PROCESSOR_DIVOID_URL": "https://user:" + password + "@graph.example/api",
	})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error, want an error rejecting the /api trap")
	}
	if strings.Contains(err.Error(), password) {
		t.Fatalf("error = %q, must not contain the userinfo password %q", err.Error(), password)
	}
}

func TestLoadGraphRejectAPIBaseErrorOmitsABareUsernameCredentialToo(t *testing.T) {
	t.Parallel()

	const username = "sk-secretkey"
	env := validEnv(map[string]string{
		"PROCESSOR_DIVOID_URL": "https://" + username + "@graph.example/api",
	})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error, want an error rejecting the /api trap")
	}
	if strings.Contains(err.Error(), username) {
		t.Fatalf("error = %q, must not contain the userinfo username %q", err.Error(), username)
	}
	if !strings.Contains(err.Error(), "graph.example") {
		t.Fatalf("error = %q, lost the host", err.Error())
	}
}

func TestLoadGraphErrorsWhenDivoidKeyAbsent(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)
	delete(env, "PROCESSOR_DIVOID_KEY")

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error with PROCESSOR_DIVOID_KEY absent, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_DIVOID_KEY") {
		t.Fatalf("error = %q, want it to name PROCESSOR_DIVOID_KEY", err.Error())
	}
}

func TestLoadGraphErrorsWhenDivoidKeyPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_DIVOID_KEY": ""})

	_, err := loadGraph(fixedLookup(env))
	if err == nil {
		t.Fatal("loadGraph returned nil error for an empty PROCESSOR_DIVOID_KEY, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_DIVOID_KEY") {
		t.Fatalf("error = %q, want it to name PROCESSOR_DIVOID_KEY", err.Error())
	}
}

func TestLoadGraphUsesDivoidKeyVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	const want = "sekrit-value-99"
	env := validEnv(map[string]string{"PROCESSOR_DIVOID_KEY": want})

	cfg, err := loadGraph(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadGraph: %v", err)
	}
	if cfg.Key != want {
		t.Fatalf("divoidKey = %q, want %q", cfg.Key, want)
	}
}

func TestGraphBootConfigLoadsWhenNoModelVariableIsSet(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"PROCESSOR_DIVOID_URL": "https://graph.example",
		"PROCESSOR_DIVOID_KEY": "test-key-12345",
	}

	cfg, err := loadGraph(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadGraph with no model variable set: %v", err)
	}
	if cfg.URL != env["PROCESSOR_DIVOID_URL"] {
		t.Fatalf("divoidURL = %q, want %q", cfg.URL, env["PROCESSOR_DIVOID_URL"])
	}
	if cfg.Key != env["PROCESSOR_DIVOID_KEY"] {
		t.Fatalf("divoidKey = %q, want %q", cfg.Key, env["PROCESSOR_DIVOID_KEY"])
	}
}

func TestBootConfigErrorsNameTheVariableAndNeverItsValue(t *testing.T) {
	t.Parallel()

	const secret = "sekrit-value-99"

	graphEnv := validEnv(map[string]string{
		"PROCESSOR_DIVOID_KEY": secret,
		"PROCESSOR_DIVOID_URL": "",
	})

	_, err := loadGraph(fixedLookup(graphEnv))
	if err == nil {
		t.Fatal("loadGraph returned nil error for an empty PROCESSOR_DIVOID_URL, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_DIVOID_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_DIVOID_URL", err.Error())
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error = %q, must not contain the secret value %q", err.Error(), secret)
	}

	modelEnv := validEnv(map[string]string{
		"PROCESSOR_MODEL_KEY": secret,
		"PROCESSOR_MODEL_ID":  "",
	})

	_, err = loadModel(fixedLookup(modelEnv))
	if err == nil {
		t.Fatal("loadModel returned nil error for an empty PROCESSOR_MODEL_ID, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_ID") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_ID", err.Error())
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error = %q, must not contain the secret value %q", err.Error(), secret)
	}
}

func TestModelBootConfigErrorsWhenTheModelUrlIsAbsent(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)
	delete(env, "PROCESSOR_MODEL_URL")

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error with PROCESSOR_MODEL_URL absent, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_URL", err.Error())
	}
}

func TestLoadModelErrorsWhenModelURLPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_URL": ""})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for an empty PROCESSOR_MODEL_URL, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_URL", err.Error())
	}
}

func TestLoadModelUsesModelURLVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	const want = "https://custom.model.internal/v1"
	env := validEnv(map[string]string{"PROCESSOR_MODEL_URL": want})

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.URL != want {
		t.Fatalf("modelURL = %q, want %q", cfg.URL, want)
	}
}

func TestLoadModelErrorsWhenModelIDAbsent(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)
	delete(env, "PROCESSOR_MODEL_ID")

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error with PROCESSOR_MODEL_ID absent, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_ID") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_ID", err.Error())
	}
}

func TestLoadModelErrorsWhenModelIDPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_ID": ""})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for an empty PROCESSOR_MODEL_ID, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_ID") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_ID", err.Error())
	}
}

func TestLoadModelUsesModelIDVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	const want = "llama-3.1-8b-instruct"
	env := validEnv(map[string]string{"PROCESSOR_MODEL_ID": want})

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.ID != want {
		t.Fatalf("modelID = %q, want %q", cfg.ID, want)
	}
}

func TestLoadModelLeavesModelKeyEmptyWhenAbsent(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)
	delete(env, "PROCESSOR_MODEL_KEY")

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.Key != "" {
		t.Fatalf("modelKey = %q, want empty when PROCESSOR_MODEL_KEY is absent (no Authorization header is sent)", cfg.Key)
	}
}

func TestLoadModelErrorsWhenModelKeyPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_KEY": ""})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for an empty PROCESSOR_MODEL_KEY, want an error — an empty value is a mistake, never a way to spell \"no auth\"")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_KEY") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_KEY", err.Error())
	}
}

func TestLoadModelUsesModelKeyVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	const want = "local-runtime-key-1"
	env := validEnv(map[string]string{"PROCESSOR_MODEL_KEY": want})

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.Key != want {
		t.Fatalf("modelKey = %q, want %q", cfg.Key, want)
	}
}

func TestLoadModelDefaultsTemperatureToPointTwoWhenAbsent(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)
	delete(env, "PROCESSOR_MODEL_TEMPERATURE")

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.Temperature == nil || *cfg.Temperature != 0.2 {
		t.Fatalf("modelTemperature = %v, want a pointer to 0.2 (a little sampling range) when PROCESSOR_MODEL_TEMPERATURE is absent", cfg.Temperature)
	}
}

func TestLoadModelErrorsWhenTemperaturePresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_TEMPERATURE": ""})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for an empty PROCESSOR_MODEL_TEMPERATURE, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_TEMPERATURE") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_TEMPERATURE", err.Error())
	}
}

func TestLoadModelErrorsWhenTemperatureIsNotANumber(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_TEMPERATURE": "warm"})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for a non-numeric PROCESSOR_MODEL_TEMPERATURE, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_TEMPERATURE") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_TEMPERATURE", err.Error())
	}
}

func TestLoadModelUsesTemperatureVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_TEMPERATURE": "0.65"})

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.Temperature == nil || *cfg.Temperature != 0.65 {
		t.Fatalf("modelTemperature = %v, want a pointer to 0.65", cfg.Temperature)
	}
}

func TestLoadModelLeavesTopPNilWhenAbsent(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)
	delete(env, "PROCESSOR_MODEL_TOP_P")

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.TopP != nil {
		t.Fatalf("modelTopP = %v, want nil when PROCESSOR_MODEL_TOP_P is absent — there is no default and none is silently sent", cfg.TopP)
	}
}

func TestLoadModelErrorsWhenTopPPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_TOP_P": ""})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for an empty PROCESSOR_MODEL_TOP_P, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_TOP_P") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_TOP_P", err.Error())
	}
}

func TestLoadModelErrorsWhenTopPIsNotANumber(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_TOP_P": "wide"})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for a non-numeric PROCESSOR_MODEL_TOP_P, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_TOP_P") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_TOP_P", err.Error())
	}
}

func TestLoadModelUsesTopPVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_TOP_P": "0.9"})

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.TopP == nil || *cfg.TopP != 0.9 {
		t.Fatalf("modelTopP = %v, want a pointer to 0.9", cfg.TopP)
	}
}

func TestExportedLoadersReadTheProcessEnvironment(t *testing.T) {
	t.Setenv("PROCESSOR_HTTP_ADDR", "0.0.0.0:7070")
	t.Setenv("PROCESSOR_DIVOID_URL", "https://env.graph.example")
	t.Setenv("PROCESSOR_DIVOID_KEY", "env-graph-key")
	t.Setenv("PROCESSOR_MODEL_URL", "https://env.model.example/v1")
	t.Setenv("PROCESSOR_MODEL_ID", "env-model-id")
	t.Setenv("PROCESSOR_MODEL_KEY", "env-model-key")
	t.Setenv("PROCESSOR_MODEL_TEMPERATURE", "0.55")
	t.Setenv("PROCESSOR_MODEL_TOP_P", "0.8")

	addr, err := LoadHTTPAddr()
	if err != nil {
		t.Fatalf("LoadHTTPAddr: %v", err)
	}
	if addr != "0.0.0.0:7070" {
		t.Fatalf("httpAddr = %q, want %q", addr, "0.0.0.0:7070")
	}

	graph, err := LoadGraph()
	if err != nil {
		t.Fatalf("LoadGraph: %v", err)
	}
	if graph.URL != "https://env.graph.example" || graph.Key != "env-graph-key" {
		t.Fatalf("graph = %+v, want the PROCESSOR_DIVOID_ variables", graph)
	}

	model, err := LoadModel()
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	if model.URL != "https://env.model.example/v1" || model.ID != "env-model-id" || model.Key != "env-model-key" {
		t.Fatalf("model = %+v, want the PROCESSOR_MODEL_ variables", model)
	}
	if model.Temperature == nil || *model.Temperature != 0.55 {
		t.Fatalf("model.Temperature = %v, want a pointer to 0.55", model.Temperature)
	}
	if model.TopP == nil || *model.TopP != 0.8 {
		t.Fatalf("model.TopP = %v, want a pointer to 0.8", model.TopP)
	}
}

func TestLoadWorkspaceDirIsEmptyWhenAbsentRatherThanDefaultedToAPathOnDisk(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)
	delete(env, "PROCESSOR_WORKSPACE_DIR")

	dir, err := loadWorkspaceDir(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadWorkspaceDir: %v", err)
	}
	if dir != "" {
		t.Fatalf("workspace dir = %q, want empty when PROCESSOR_WORKSPACE_DIR is absent — no directory is invented for the service to write into", dir)
	}
}

func TestLoadWorkspaceDirErrorsWhenPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_WORKSPACE_DIR": ""})

	_, err := loadWorkspaceDir(fixedLookup(env))
	if err == nil {
		t.Fatal("loadWorkspaceDir succeeded on an explicitly emptied variable, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_WORKSPACE_DIR") {
		t.Fatalf("error = %q, want it to name the variable", err)
	}
}

func TestLoadWorkspaceDirUsesTheValueVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	const want = "/var/lib/processor/runs"
	env := validEnv(map[string]string{"PROCESSOR_WORKSPACE_DIR": want})

	dir, err := loadWorkspaceDir(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadWorkspaceDir: %v", err)
	}
	if dir != want {
		t.Fatalf("workspace dir = %q, want %q", dir, want)
	}
}

func TestLoadModelDefaultsTheProtocolToOpenAICompatWhenTheVariableIsAbsent(t *testing.T) {
	t.Parallel()

	cfg, err := loadModel(fixedLookup(validEnv(nil)))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.Protocol != ProtocolOpenAICompat {
		t.Fatalf("Protocol = %q, want %q — an absent variable must keep the adapter the service already had", cfg.Protocol, ProtocolOpenAICompat)
	}
}

func TestLoadModelCarriesTheOllamaProtocolWhenTheVariableSelectsIt(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_PROTOCOL": "ollama"})

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.Protocol != ProtocolOllama {
		t.Fatalf("Protocol = %q, want %q", cfg.Protocol, ProtocolOllama)
	}
}

func TestLoadModelErrorsWhenTheProtocolIsPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_PROTOCOL": ""})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for an empty PROCESSOR_MODEL_PROTOCOL, want an error")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_MODEL_PROTOCOL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_MODEL_PROTOCOL", err.Error())
	}
}

func TestLoadModelErrorsWhenTheProtocolNamesNoAdapterAndTellsTheOperatorTheAcceptedValues(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_PROTOCOL": "anthropic"})

	_, err := loadModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadModel returned nil error for a protocol with no adapter, want an error")
	}
	if !strings.Contains(err.Error(), quoted("anthropic")) {
		t.Fatalf("error = %q, want it to quote the supplied value", err.Error())
	}
	if !strings.Contains(err.Error(), quoted(ProtocolOpenAICompat)) || !strings.Contains(err.Error(), quoted(ProtocolOllama)) {
		t.Fatalf("error = %q, want it to name both accepted values so the operator can correct it", err.Error())
	}
}

func TestLoadModelKeyStaysOptionalUnderTheOllamaProtocolBecauseALocalHostNeedsNone(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_MODEL_PROTOCOL": "ollama"})
	delete(env, "PROCESSOR_MODEL_KEY")

	cfg, err := loadModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if cfg.Key != "" {
		t.Fatalf("Key = %q, want empty", cfg.Key)
	}
}

func TestLoadCondenseModelIsUnconfiguredWhenOnlyTheTurnsModelIsSet(t *testing.T) {
	t.Parallel()

	env := validEnv(nil)

	cfg, configured, err := loadCondenseModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadCondenseModel: %v", err)
	}
	if configured {
		t.Fatal("configured = true with no PROCESSOR_CONDENSE_MODEL_* set, want false — the turn's own model must never be a fallback")
	}
	if !reflect.DeepEqual(cfg, ModelConfig{}) {
		t.Fatalf("cfg = %+v, want the zero value when unconfigured", cfg)
	}
}

func TestLoadCondenseModelErrorsWhenURLPresentButEmpty(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_CONDENSE_MODEL_URL": ""})

	_, configured, err := loadCondenseModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadCondenseModel returned nil error for an empty PROCESSOR_CONDENSE_MODEL_URL, want an error")
	}
	if configured {
		t.Fatal("configured = true alongside an error, want false")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_CONDENSE_MODEL_URL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_CONDENSE_MODEL_URL", err.Error())
	}
}

func TestLoadCondenseModelIsConfiguredOnceItsURLIsSet(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{
		"PROCESSOR_CONDENSE_MODEL_URL": "https://condense.example/v1",
		"PROCESSOR_CONDENSE_MODEL_ID":  "gemma-3-12b-it",
	})

	cfg, configured, err := loadCondenseModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadCondenseModel: %v", err)
	}
	if !configured {
		t.Fatal("configured = false with PROCESSOR_CONDENSE_MODEL_URL and _ID set, want true")
	}
	if cfg.URL != "https://condense.example/v1" || cfg.ID != "gemma-3-12b-it" {
		t.Fatalf("cfg = %+v, want the URL and ID used verbatim", cfg)
	}
	if cfg.Protocol != ProtocolOpenAICompat {
		t.Fatalf("cfg.Protocol = %q, want the default %q", cfg.Protocol, ProtocolOpenAICompat)
	}
	if cfg.Temperature == nil || *cfg.Temperature != 0.2 {
		t.Fatalf("cfg.Temperature = %v, want a pointer to 0.2 by default, exactly like the turn's own model", cfg.Temperature)
	}
}

func TestLoadCondenseModelErrorsWhenIDAbsentEvenThoughURLIsSet(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_CONDENSE_MODEL_URL": "https://condense.example/v1"})

	_, configured, err := loadCondenseModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadCondenseModel returned nil error with the URL set but no ID, want an error — a half-configured fill is a misconfiguration, not an off switch")
	}
	if configured {
		t.Fatal("configured = true alongside an error, want false")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_CONDENSE_MODEL_ID") {
		t.Fatalf("error = %q, want it to name PROCESSOR_CONDENSE_MODEL_ID", err.Error())
	}
}

func TestLoadCondenseModelNeverFallsBackToTheTurnsOwnModelFields(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{
		"PROCESSOR_CONDENSE_MODEL_URL": "https://condense.example/v1",
		"PROCESSOR_CONDENSE_MODEL_ID":  "gemma-3-12b-it",
		"PROCESSOR_MODEL_URL":          "https://turn.example/v1",
		"PROCESSOR_MODEL_ID":           "qwen3-coder:30b",
		"PROCESSOR_MODEL_KEY":          "turn-key",
	})

	cfg, configured, err := loadCondenseModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadCondenseModel: %v", err)
	}
	if !configured {
		t.Fatal("configured = false, want true")
	}
	if cfg.URL == "https://turn.example/v1" || cfg.ID == "qwen3-coder:30b" || cfg.Key == "turn-key" {
		t.Fatalf("cfg = %+v, want the condense-only fields, never the turn's PROCESSOR_MODEL_* values", cfg)
	}
	if cfg.URL != "https://condense.example/v1" || cfg.ID != "gemma-3-12b-it" {
		t.Fatalf("cfg = %+v, want its own configured URL and ID", cfg)
	}
}

func TestLoadCondenseModelCarriesTheOllamaProtocolWhenTheVariableSelectsIt(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{
		"PROCESSOR_CONDENSE_MODEL_URL":      "http://gangolf:11434",
		"PROCESSOR_CONDENSE_MODEL_ID":       "gemma3",
		"PROCESSOR_CONDENSE_MODEL_PROTOCOL": "ollama",
	})

	cfg, configured, err := loadCondenseModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadCondenseModel: %v", err)
	}
	if !configured {
		t.Fatal("configured = false, want true")
	}
	if cfg.Protocol != ProtocolOllama {
		t.Fatalf("cfg.Protocol = %q, want %q", cfg.Protocol, ProtocolOllama)
	}
}

func TestLoadCondenseModelErrorsWhenTheProtocolNamesNoAdapter(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{
		"PROCESSOR_CONDENSE_MODEL_URL":      "https://condense.example/v1",
		"PROCESSOR_CONDENSE_MODEL_ID":       "m",
		"PROCESSOR_CONDENSE_MODEL_PROTOCOL": "anthropic",
	})

	_, configured, err := loadCondenseModel(fixedLookup(env))
	if err == nil {
		t.Fatal("loadCondenseModel returned nil error for a protocol with no adapter, want an error")
	}
	if configured {
		t.Fatal("configured = true alongside an error, want false")
	}
	if !strings.Contains(err.Error(), "PROCESSOR_CONDENSE_MODEL_PROTOCOL") {
		t.Fatalf("error = %q, want it to name PROCESSOR_CONDENSE_MODEL_PROTOCOL", err.Error())
	}
}

func TestLoadCondenseModelUsesTemperatureAndTopPVerbatimWhenPresent(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{
		"PROCESSOR_CONDENSE_MODEL_URL":         "https://condense.example/v1",
		"PROCESSOR_CONDENSE_MODEL_ID":          "m",
		"PROCESSOR_CONDENSE_MODEL_TEMPERATURE": "0",
		"PROCESSOR_CONDENSE_MODEL_TOP_P":       "0.9",
	})

	cfg, configured, err := loadCondenseModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadCondenseModel: %v", err)
	}
	if !configured {
		t.Fatal("configured = false, want true")
	}
	if cfg.Temperature == nil || *cfg.Temperature != 0 {
		t.Fatalf("cfg.Temperature = %v, want a pointer to 0", cfg.Temperature)
	}
	if cfg.TopP == nil || *cfg.TopP != 0.9 {
		t.Fatalf("cfg.TopP = %v, want a pointer to 0.9", cfg.TopP)
	}
}

func TestLoadCondenseModelKeyStaysOptional(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{
		"PROCESSOR_CONDENSE_MODEL_URL": "https://condense.example/v1",
		"PROCESSOR_CONDENSE_MODEL_ID":  "m",
	})

	cfg, configured, err := loadCondenseModel(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadCondenseModel: %v", err)
	}
	if !configured {
		t.Fatal("configured = false, want true")
	}
	if cfg.Key != "" {
		t.Fatalf("cfg.Key = %q, want empty", cfg.Key)
	}
}

func TestLoadLANAddrAbsentMeansNoSecondListener(t *testing.T) {
	t.Parallel()

	addr, enabled, err := loadLANAddr(fixedLookup(validEnv(nil)), "127.0.0.1:8080")
	if err != nil || enabled || addr != "" {
		t.Fatalf("absent: addr %q enabled %v err %v, want none", addr, enabled, err)
	}
}

func TestLoadLANAddrAcceptsASpecificAddressVerbatim(t *testing.T) {
	t.Parallel()

	const want = "192.168.178.21:8080"
	addr, enabled, err := loadLANAddr(fixedLookup(validEnv(map[string]string{"PROCESSOR_LAN_ADDR": want})), "127.0.0.1:8080")
	if err != nil || !enabled || addr != want {
		t.Fatalf("valid: addr %q enabled %v err %v, want %q enabled", addr, enabled, err, want)
	}
}

func TestLoadLANAddrRefusesWhatCannotBeASeparateSpecificListener(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ value, want string }{
		"empty":        {"", "set but empty"},
		"same as main": {"127.0.0.1:8080", "same as PROCESSOR_HTTP_ADDR"},
		"wildcard v4":  {"0.0.0.0:8080", "wildcard"},
		"wildcard v6":  {"[::]:8080", "wildcard"},
		"long v6 any":  {"[0:0:0:0:0:0:0:0]:8080", "wildcard"},
		"no host":      {":8080", "wildcard"},
		"zoned v6 any": {"[::%1]:8080", "wildcard"},
		"no port":      {"192.168.178.21", "not host:port"},
	} {
		_, enabled, err := loadLANAddr(fixedLookup(validEnv(map[string]string{"PROCESSOR_LAN_ADDR": c.value})), "127.0.0.1:8080")
		if enabled || err == nil || !strings.Contains(err.Error(), "PROCESSOR_LAN_ADDR") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: enabled %v err %v, want a boot error naming the variable and %q", name, enabled, err, c.want)
		}
	}
}
