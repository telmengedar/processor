package server

import (
	"net/http"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/server/workflowapi"
	"github.com/telmengedar/processor/internal/workflow"
)

// Workflow is the workflow-graph API configuration; the zero value serves nothing.
type Workflow struct {
	token  string
	reader *workflow.Reader
	runs   *workflow.Runs
}

// NewWorkflow configures the workflow API behind token, recording runs through runs when it is not nil; an empty token leaves every route unavailable.
func NewWorkflow(token string, reader *workflow.Reader, runs *workflow.Runs) *Workflow {
	return &Workflow{token: token, reader: reader, runs: runs}
}

func (wf *Workflow) recorder() *workflow.Runs {
	if wf == nil {
		return nil
	}
	return wf.runs
}

func (wf *Workflow) handler(engine *process.Engine) http.Handler {
	if wf == nil {
		return workflowapi.New("", nil, nil, engine)
	}
	return workflowapi.New(wf.token, wf.reader, wf.runs, engine)
}
