package boot

import (
	"os"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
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

func TestLoadOutboundCredentials_BridgeVariableSet_ReadsTheTeamsCredential(t *testing.T) {
	t.Setenv("PROCESSOR_OUTBOUND_TEAMS_TOKEN", "fixture-bridge")
	if got := LoadOutboundCredentials().Teams; got != "fixture-bridge" {
		t.Fatal("credential not read", got)
	}
	os.Unsetenv("PROCESSOR_OUTBOUND_TEAMS_TOKEN")
	if got := LoadOutboundCredentials().Teams; got != "" {
		t.Fatal("absent credential invented", got)
	}
}

func TestLoadOutboundCredentials_EachVariable_ReadsItsOwnCredential(t *testing.T) {
	t.Setenv("PROCESSOR_OUTBOUND_TEST_TOKEN", "fixture-test")
	t.Setenv("PROCESSOR_OUTBOUND_REAL_TOKEN", "fixture-real")
	t.Setenv("PROCESSOR_OUTBOUND_APPROVER_TOKEN", "fixture-approver")
	want := process.OutboundCredentials{Test: "fixture-test", Real: "fixture-real", Approver: "fixture-approver"}
	if got := LoadOutboundCredentials(); got != want {
		t.Fatal("credential not read", got)
	}
	os.Unsetenv("PROCESSOR_OUTBOUND_TEST_TOKEN")
	os.Unsetenv("PROCESSOR_OUTBOUND_REAL_TOKEN")
	os.Unsetenv("PROCESSOR_OUTBOUND_APPROVER_TOKEN")
	if got := LoadOutboundCredentials(); got != (process.OutboundCredentials{}) {
		t.Fatal("absent credential invented", got)
	}
}
