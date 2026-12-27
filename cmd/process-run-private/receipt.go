package main

import "encoding/json"

type receipt struct {
	Reads                       int             `json:"reads"`
	ReadBytes                   int             `json:"readBytes"`
	DomainMeasurementsAvailable bool            `json:"domainMeasurementsAvailable"`
	ProcessID                   int64           `json:"processId"`
	ProcessSHA256               string          `json:"processSha256"`
	MemoryRootID                int64           `json:"memoryRootId"`
	HelperBuild                 string          `json:"helperBuild"`
	NativeStatus                string          `json:"nativeStatus"`
	NativeErrorCode             string          `json:"nativeErrorCode,omitempty"`
	Outcome                     string          `json:"outcome"`
	Hold                        bool            `json:"hold"`
	ElapsedMS                   int64           `json:"elapsedMS"`
	Attempts                    int             `json:"attempts"`
	SuccessfulCompletions       int             `json:"successfulCompletions"`
	Lists                       int             `json:"lists"`
	Rows                        int             `json:"rows"`
	ListBytes                   int             `json:"listBytes"`
	Applies                     int             `json:"applies"`
	NodesCreated                int             `json:"nodesCreated"`
	NodesUpdated                int             `json:"nodesUpdated"`
	NodesUnchanged              int             `json:"nodesUnchanged"`
	EdgesAdded                  int             `json:"edgesAdded"`
	EdgesUpdated                int             `json:"edgesUpdated"`
	EdgesRemoved                int             `json:"edgesRemoved"`
	Affected                    int             `json:"affected"`
	ReceiptStatuses             map[string]int  `json:"receiptStatuses,omitempty"`
	ResolvedIDs                 []int64         `json:"resolvedIds,omitempty"`
	InvocationID                string          `json:"invocationId,omitempty"`
	ResultStatus                string          `json:"resultStatus"`
	Result                      json.RawMessage `json:"result,omitempty"`
}

func safeCode(s string) string {
	switch s {
	case "invalid_request", "invalid_arguments", "invalid_definition", "definition_changed", "graph_unavailable", "model_unavailable", "model_budget_refused", "model_rate_limited", "model_context_exceeded", "process_cancelled", "invalid_model", "process_not_unique", "context_bound", "context_budget", "visit_limit", "judgement_limit", "dispatch_limit", "invalid_binding", "invalid_execute", "invalid_output", "invalid_decision", "invalid_transition", "no_answer", "output_limit", "tool_input", "tool_not_allowed", "caller_unavailable", "script_failed", "script_timeout", "task_budget", "shutdown":
		return s
	default:
		return "native_failure"
	}
}
