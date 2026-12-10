package boot

import (
	"strings"
	"testing"
	"time"
)

func TestLimitsAreZeroWhereTheDeploymentOverridesNone(t *testing.T) {
	t.Parallel()

	limits, err := loadLimits(fixedLookup(validEnv(nil)))
	if err != nil {
		t.Fatalf("loadLimits: %v", err)
	}
	if limits != (LimitsConfig{}) {
		t.Fatalf("limits = %+v, want every member zero so each bound stays the product's own", limits)
	}
}

func TestTheLimitVariablesAreReadUnderTheirDocumentedNames(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{"PROCESSOR_RUN_BOUND": "1h", "PROCESSOR_MODEL_TIMEOUT": "2m", "PROCESSOR_CONTEXT_BYTES": "4096", "PROCESSOR_SHUTDOWN_GRACE": "20m"})
	limits, err := loadLimits(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadLimits: %v", err)
	}
	want := LimitsConfig{RunBound: time.Hour, ModelTimeout: 2 * time.Minute, ContextBytes: 4096, ShutdownGrace: 20 * time.Minute}
	if limits != want {
		t.Fatalf("limits = %+v, want %+v", limits, want)
	}
}

func TestLimitsCarryTheValuesTheDeploymentSet(t *testing.T) {
	t.Parallel()

	env := validEnv(map[string]string{envRunBound: "1h30m", envModelTimeout: "900s", envContextBytes: "98304", envShutdownGrace: "20m"})

	limits, err := loadLimits(fixedLookup(env))
	if err != nil {
		t.Fatalf("loadLimits: %v", err)
	}
	want := LimitsConfig{RunBound: 90 * time.Minute, ModelTimeout: 15 * time.Minute, ContextBytes: 98304, ShutdownGrace: 20 * time.Minute}
	if limits != want {
		t.Fatalf("limits = %+v, want %+v", limits, want)
	}
}

func TestAnInvalidLimitIsAStartupErrorNamingItsVariable(t *testing.T) {
	t.Parallel()

	cases := []struct{ key, value string }{
		{envRunBound, ""},
		{envRunBound, "soon"},
		{envRunBound, "60"},
		{envRunBound, "0s"},
		{envRunBound, "-5m"},
		{envModelTimeout, ""},
		{envModelTimeout, "soon"},
		{envModelTimeout, "0"},
		{envModelTimeout, "-1s"},
		{envShutdownGrace, ""},
		{envShutdownGrace, "soon"},
		{envShutdownGrace, "0s"},
		{envShutdownGrace, "-1m"},
		{envContextBytes, ""},
		{envContextBytes, "large"},
		{envContextBytes, "96KiB"},
		{envContextBytes, "1.5"},
		{envContextBytes, "0"},
		{envContextBytes, "-32768"},
	}
	for _, tc := range cases {
		_, err := loadLimits(fixedLookup(validEnv(map[string]string{tc.key: tc.value})))
		if err == nil {
			t.Fatalf("%s = %q was accepted", tc.key, tc.value)
		}
		if !strings.Contains(err.Error(), tc.key) {
			t.Fatalf("%s = %q: err = %v, want it to name the variable", tc.key, tc.value, err)
		}
	}
}
