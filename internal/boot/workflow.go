package boot

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// LoadWorkflow reads the workflow API credential; absent means the API stays unavailable.
func LoadWorkflow() (string, error) {
	token, present := os.LookupEnv("PROCESSOR_WORKFLOW_TOKEN")
	if !present {
		return "", nil
	}
	if token == "" || strings.TrimSpace(token) != token {
		return "", fmt.Errorf("PROCESSOR_WORKFLOW_TOKEN must be non-empty without surrounding whitespace")
	}
	return token, nil
}

// LoadWorkflowRoot reads the graph node run records are filed under; absent means runs are not recorded.
func LoadWorkflowRoot() (int64, error) {
	raw, present := os.LookupEnv("PROCESSOR_WORKFLOW_ROOT")
	if !present {
		return 0, nil
	}
	root, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || root <= 0 {
		return 0, fmt.Errorf("PROCESSOR_WORKFLOW_ROOT must be a positive node id")
	}
	return root, nil
}

const envRunsAddr = "PROCESSOR_RUNS_ADDR"

// LoadRunsAddr returns the address of the token-only run listener and whether one is configured at all; PROCESSOR_RUNS_ADDR absent means enabled is false.
func LoadRunsAddr(httpAddr, lanAddr, token string, root int64) (addr string, enabled bool, err error) {
	return loadRunsAddr(lookupEnv, httpAddr, lanAddr, token, root)
}

func loadRunsAddr(lookup lookupFunc, httpAddr, lanAddr, token string, root int64) (string, bool, error) {
	addr, present := lookup(envRunsAddr)
	if !present {
		return "", false, nil
	}
	if addr == "" {
		return "", false, fmt.Errorf("%s is set but empty", envRunsAddr)
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return "", false, fmt.Errorf("%s is %q, which is not host:port: %w", envRunsAddr, addr, err)
	}
	if addr == httpAddr || addr == lanAddr {
		return "", false, fmt.Errorf("%s is %q, the address of another listener; the run listener needs its own", envRunsAddr, addr)
	}
	if token == "" || root == 0 {
		return "", false, fmt.Errorf("%s is set, which needs both PROCESSOR_WORKFLOW_TOKEN and PROCESSOR_WORKFLOW_ROOT", envRunsAddr)
	}
	return addr, true, nil
}
