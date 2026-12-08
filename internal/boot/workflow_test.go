package boot

import (
	"os"
	"testing"
)

func TestWorkflowCredentialIsOptionalButNeverEmptyOrPadded(t *testing.T) {
	t.Setenv("PROCESSOR_WORKFLOW_TOKEN", "")
	os.Unsetenv("PROCESSOR_WORKFLOW_TOKEN")
	if token, err := LoadWorkflow(); err != nil || token != "" {
		t.Fatalf("absent credential: %q %v", token, err)
	}
	for _, bad := range []string{"", " ", " padded", "padded ", "tab\t"} {
		t.Setenv("PROCESSOR_WORKFLOW_TOKEN", bad)
		if token, err := LoadWorkflow(); err == nil || token != "" {
			t.Fatalf("%q accepted", bad)
		}
	}
	t.Setenv("PROCESSOR_WORKFLOW_TOKEN", "fixture-credential")
	if token, err := LoadWorkflow(); err != nil || token != "fixture-credential" {
		t.Fatalf("valid credential: %q %v", token, err)
	}
}
