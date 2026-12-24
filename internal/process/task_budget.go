package process

import "context"

const (
	taskVisitLimit    = 64
	taskModelLimit    = 16
	taskDispatchLimit = 32
	taskRunLimit      = 5
)

type TaskUsage struct {
	Visits      int `json:"visits"`
	Exceptions  int `json:"exceptions"`
	ModelCalls  int `json:"modelCalls"`
	Dispatches  int `json:"dispatches"`
	Generations int `json:"generations"`
	Executions  int `json:"executions"`
	Runs        int `json:"runs"`
	InTokens    int `json:"inTokens"`
	OutTokens   int `json:"outTokens"`
}

type taskScope struct {
	grounding      *groundExecution
	caller         *callerTask
	controlError   *Error
	outbound       *OutboundState
	repair         map[string]any
	request        TaskRequest
	childArguments map[string]any
	clarifications map[string]any
	lastFailure    map[string]any
	readOutage     bool
	current        Capability
	ran            childExecution
	failures       []taskFailure
	attempt        taskFailure
	generated      bool
	pin            Member
	operator       *Operator
	budget         *TaskUsage
	depth          int
	snapshot       *Snapshot
	offered        map[int64]Capability
	published      map[int64]Capability
	drafts         map[string]bool
}

func (s *taskScope) charge(ctx context.Context, kind string) error {
	if s.controlError != nil {
		return s.controlError
	}
	if ctx.Err() != nil {
		return failure("process_cancelled", "task deadline reached")
	}
	var count *int
	limit := 0
	switch kind {
	case "visit":
		count = &s.budget.Visits
		limit = taskVisitLimit
	case "exception":
		count = &s.budget.Exceptions
		limit = s.budget.Runs
	case "model":
		count = &s.budget.ModelCalls
		limit = taskModelLimit
	case "dispatch":
		count = &s.budget.Dispatches
		limit = taskDispatchLimit
	case "run":
		count = &s.budget.Runs
		limit = taskRunLimit
	case "generation":
		count = &s.budget.Generations
		limit = 2
	case "execution":
		count = &s.budget.Executions
		limit = 2
	}
	if count == nil || *count >= limit {
		return failure("task_budget", "shared task budget exhausted")
	}
	*count++
	return nil
}
