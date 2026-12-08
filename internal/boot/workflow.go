package boot

import (
	"fmt"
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
