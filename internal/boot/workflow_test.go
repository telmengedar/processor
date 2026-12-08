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

func TestWorkflowRootIsOptionalButAlwaysAPositiveNodeID(t *testing.T) {
	os.Unsetenv("PROCESSOR_WORKFLOW_ROOT")
	if root, err := LoadWorkflowRoot(); err != nil || root != 0 {
		t.Fatalf("absent root: %d %v", root, err)
	}
	for _, bad := range []string{"", " 7", "7 ", "0", "-3", "abc", "1.5"} {
		t.Setenv("PROCESSOR_WORKFLOW_ROOT", bad)
		if root, err := LoadWorkflowRoot(); err == nil || root != 0 {
			t.Fatalf("%q accepted as %d", bad, root)
		}
	}
	t.Setenv("PROCESSOR_WORKFLOW_ROOT", "4711")
	if root, err := LoadWorkflowRoot(); err != nil || root != 4711 {
		t.Fatalf("valid root: %d %v", root, err)
	}
}
