package boot

import (
	"fmt"
	"os"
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
