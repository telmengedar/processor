package main

// receipt is deliberately independent of native Response and domain Output.
type receipt struct {
	Reads                       int            `json:"reads"`
	ReadBytes                   int            `json:"readBytes"`
	DomainMeasurementsAvailable bool           `json:"domainMeasurementsAvailable"`
	ProcessID                   int64          `json:"processId"`
	ProcessSHA256               string         `json:"processSha256"`
	MemoryRootID                int64          `json:"memoryRootId"`
	HelperBuild                 string         `json:"helperBuild"`
	NativeStatus                string         `json:"nativeStatus"`
	NativeErrorCode             string         `json:"nativeErrorCode,omitempty"`
	Outcome                     string         `json:"outcome"`
	Hold                        bool           `json:"hold"`
	ElapsedMS                   int64          `json:"elapsedMS"`
	Attempts                    int            `json:"attempts"`
	SuccessfulCompletions       int            `json:"successfulCompletions"`
	Model                       string         `json:"model"`
	ModelSource                 string         `json:"modelSource"`
	Thinking                    string         `json:"thinking"`
	Lists                       int            `json:"lists"`
	Rows                        int            `json:"rows"`
	ListBytes                   int            `json:"listBytes"`
	Applies                     int            `json:"applies"`
	NodesCreated                int            `json:"nodesCreated"`
	NodesUpdated                int            `json:"nodesUpdated"`
	NodesUnchanged              int            `json:"nodesUnchanged"`
	EdgesAdded                  int            `json:"edgesAdded"`
	EdgesUpdated                int            `json:"edgesUpdated"`
	EdgesRemoved                int            `json:"edgesRemoved"`
	Affected                    int            `json:"affected"`
	ReceiptStatuses             map[string]int `json:"receiptStatuses,omitempty"`
	ResolvedIDs                 []int64        `json:"resolvedIds,omitempty"`
}

func safeCode(s string) string {
	switch s {
	case "invalid_request", "invalid_arguments", "invalid_definition", "definition_changed", "graph_unavailable", "model_unavailable", "model_budget_refused", "model_rate_limited", "process_cancelled", "invalid_model", "process_not_unique", "context_budget", "script_failed", "script_timeout", "task_budget", "shutdown":
		return s
	default:
		return "native_failure"
	}
}
