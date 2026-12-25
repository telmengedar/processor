package main

import (
	"strings"
	"testing"
)

func TestConfigurationErrorsFailBeforeTheServiceTakesItsPort(t *testing.T) {
	cases := []struct {
		name  string
		env   map[string]string
		named string
	}{
		{"empty workflow token", map[string]string{"PROCESSOR_WORKFLOW_TOKEN": ""}, "PROCESSOR_WORKFLOW_TOKEN"},
		{"padded workflow token", map[string]string{"PROCESSOR_WORKFLOW_TOKEN": " secret "}, "PROCESSOR_WORKFLOW_TOKEN"},
		{"non-numeric workflow root", map[string]string{"PROCESSOR_WORKFLOW_ROOT": "abc"}, "PROCESSOR_WORKFLOW_ROOT"},
		{"non-positive workflow root", map[string]string{"PROCESSOR_WORKFLOW_ROOT": "0"}, "PROCESSOR_WORKFLOW_ROOT"},
		{"unparsable run bound", map[string]string{"PROCESSOR_RUN_BOUND": "soon"}, "PROCESSOR_RUN_BOUND"},
		{"non-positive model timeout", map[string]string{"PROCESSOR_MODEL_TIMEOUT": "0s"}, "PROCESSOR_MODEL_TIMEOUT"},
		{"shutdown grace below the legacy floor", map[string]string{"PROCESSOR_SHUTDOWN_GRACE": "10m"}, "PROCESSOR_SHUTDOWN_GRACE"},
		{"empty context bytes", map[string]string{"PROCESSOR_CONTEXT_BYTES": ""}, "PROCESSOR_CONTEXT_BYTES"},
		{"run entry without a workflow token", map[string]string{"PROCESSOR_RUNS_ADDR": "127.0.0.1:0", "PROCESSOR_WORKFLOW_ROOT": "7"}, "PROCESSOR_RUNS_ADDR"},
		{"run entry on the LAN address", map[string]string{"PROCESSOR_LAN_ADDR": "192.0.2.1:8081", "PROCESSOR_RUNS_ADDR": "192.0.2.1:8081", "PROCESSOR_WORKFLOW_TOKEN": "secret", "PROCESSOR_WORKFLOW_ROOT": "7"}, "PROCESSOR_RUNS_ADDR"},
		{"operator profile without credential", map[string]string{"PROCESSOR_OPERATOR_PROFILE": "{}"}, "operator configuration unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			code, human := bootWith(t, "")

			if code != 1 {
				t.Fatalf("exit code = %d, want 1; log=%s", code, human)
			}
			if !strings.Contains(human, tc.named) {
				t.Fatalf("the configuration error is not reported; log=%s", human)
			}
			if strings.Contains(human, "msg=listen ") {
				t.Fatalf("the service tried to bind its address before it rejected its configuration; log=%s", human)
			}
		})
	}
}
