package boot

import (
	"os"
	"strings"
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

func TestTheRunEntryAddressIsCheckedAtBoot(t *testing.T) {
	t.Parallel()

	const httpAddr, lanAddr = "127.0.0.1:8080", "192.168.178.21:8080"
	load := func(env map[string]string, token string, root int64) (string, bool, error) {
		return loadRunsAddr(fixedLookup(env), httpAddr, lanAddr, token, root)
	}
	if addr, enabled, err := load(nil, "", 0); err != nil || enabled || addr != "" {
		t.Errorf("unset: addr %q enabled %v err %v, want no entry", addr, enabled, err)
	}
	for _, addr := range []string{"0.0.0.0:8081", "[::]:8081", ":8081", "10.0.0.5:8081"} {
		got, enabled, err := load(map[string]string{"PROCESSOR_RUNS_ADDR": addr}, "token", 7)
		if err != nil || !enabled || got != addr {
			t.Errorf("%q: addr %q enabled %v err %v, want it accepted verbatim", addr, got, enabled, err)
		}
	}
	for name, c := range map[string]struct {
		value, token string
		root         int64
		want         string
	}{
		"empty":        {"", "token", 7, "set but empty"},
		"no port":      {"10.0.0.5", "token", 7, "not host:port"},
		"same as main": {httpAddr, "token", 7, "another listener"},
		"same as LAN":  {lanAddr, "token", 7, "another listener"},
		"no token":     {":8081", "", 7, "PROCESSOR_WORKFLOW_TOKEN"},
		"no root":      {":8081", "token", 0, "PROCESSOR_WORKFLOW_ROOT"},
	} {
		_, enabled, err := load(map[string]string{"PROCESSOR_RUNS_ADDR": c.value}, c.token, c.root)
		if enabled || err == nil || !strings.Contains(err.Error(), "PROCESSOR_RUNS_ADDR") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: enabled %v err %v, want a boot error naming the setting and %q", name, enabled, err, c.want)
		}
	}
}
