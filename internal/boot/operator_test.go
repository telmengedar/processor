package boot

import (
	"os"
	"strings"
	"testing"
)

func TestOperatorConfigIsOptionalAndRejectsPartialOrAmbiguousBindings(t *testing.T) {
	t.Setenv("PROCESSOR_OPERATOR_PROFILE", "")
	t.Setenv("PROCESSOR_OPERATOR_TOKEN", "")
	os.Unsetenv("PROCESSOR_OPERATOR_PROFILE")
	os.Unsetenv("PROCESSOR_OPERATOR_TOKEN")
	if _, _, enabled, err := LoadOperator(); err != nil || enabled {
		t.Fatal("absent config changed legacy startup", err)
	}
	t.Setenv("PROCESSOR_OPERATOR_TOKEN", "fixture-credential")
	if _, _, _, err := LoadOperator(); err == nil {
		t.Fatal("partial operator config accepted")
	}
	for _, raw := range []string{`{"unexpected":"fixture-sensitive-value"}`, `{} {}`, `{"realm":"one","realm":"two"}`} {
		t.Setenv("PROCESSOR_OPERATOR_PROFILE", raw)
		if _, _, _, err := LoadOperator(); err == nil || strings.Contains(err.Error(), "fixture-sensitive-value") || strings.Contains(err.Error(), "fixture-credential") {
			t.Fatal("invalid profile admitted or secret logged", err)
		}
	}
}

func TestLoadOutboundTokenReadsOnlyTheConfiguredCredential(t *testing.T) {
	t.Setenv("PROCESSOR_OUTBOUND_TEST_TOKEN", "fixture-receiver")
	if got := LoadOutboundToken(); got != "fixture-receiver" {
		t.Fatal("credential not read", got)
	}
	os.Unsetenv("PROCESSOR_OUTBOUND_TEST_TOKEN")
	if got := LoadOutboundToken(); got != "" {
		t.Fatal("absent credential invented", got)
	}
}
