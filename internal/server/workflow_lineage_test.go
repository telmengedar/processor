package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func TestProcessRoutesCarryLoopPredecessorAndSuccessorsAndTheLoopFilterListsItsRevisions(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g)
	created := createdLoop(t, h, "Chat")
	first := created.Revision.ID
	var next workflow.Published
	response := loopCall(h, "POST", loopPath(created.Loop.ID, "/revisions"), map[string]any{"baseRevision": first, "blueprint": process.WorkflowRetryExample()})
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &next) != nil || len(next.Loop.History) != 2 {
		t.Fatalf("scenario broken: %d %s", response.Code, response.Body.String())
	}
	second := next.Revision.ID

	var read map[string]any
	response = loopCall(h, "GET", "/workflow/processes/"+strconv.FormatInt(first, 10), "")
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &read) != nil {
		t.Fatalf("read: %d %s", response.Code, response.Body.String())
	}
	if read["loop"] != float64(created.Loop.ID) || read["predecessor"] != nil || !slices.Equal(read["successors"].([]any), []any{float64(second)}) {
		t.Fatalf("first revision: %s", response.Body.String())
	}
	response = loopCall(h, "GET", "/workflow/processes/"+strconv.FormatInt(second, 10), "")
	if json.Unmarshal(response.Body.Bytes(), &read) != nil || read["predecessor"] != float64(first) || len(read["successors"].([]any)) != 0 {
		t.Fatalf("second revision: %s", response.Body.String())
	}

	g.rows = workflow.ProcessPage{Rows: []workflow.ProcessRow{{ID: first, Name: "r1"}}}
	var list workflow.ProcessList
	response = loopCall(h, "GET", "/workflow/processes", "")
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &list) != nil || len(list.Processes) != 1 || list.Processes[0].Loop != created.Loop.ID || !slices.Equal(list.Processes[0].Successors, []int64{second}) {
		t.Fatalf("list: %d %s", response.Code, response.Body.String())
	}
	g.rows = workflow.ProcessPage{}
	response = loopCall(h, "GET", "/workflow/processes?loop="+strconv.FormatInt(created.Loop.ID, 10)+"&count=1", "")
	list = workflow.ProcessList{}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &list) != nil || len(list.Processes) != 1 || list.Processes[0].ID != second || list.Continue == nil || *list.Continue != 1 {
		t.Fatalf("loop filter: %d %s", response.Code, response.Body.String())
	}
	response = loopCall(h, "GET", "/workflow/processes?loop="+strconv.FormatInt(created.Loop.ID, 10)+"&count=1&continue=1", "")
	list = workflow.ProcessList{}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &list) != nil || len(list.Processes) != 1 || list.Processes[0].ID != first || list.Continue != nil {
		t.Fatalf("second loop page: %d %s", response.Code, response.Body.String())
	}
}

func TestMalformedLoopFiltersAnswer400AndAnUnknownLoopAnswers404(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g)
	created := createdLoop(t, h, "Chat")
	cases := []struct {
		name, path string
		status     int
		code       string
	}{
		{"loop zero", "/workflow/processes?loop=0", 400, "invalid_request"},
		{"loop negative", "/workflow/processes?loop=-3", 400, "invalid_request"},
		{"loop not a number", "/workflow/processes?loop=x", 400, "invalid_request"},
		{"loop empty", "/workflow/processes?loop=", 400, "invalid_request"},
		{"loop beyond the integer range", "/workflow/processes?loop=99999999999999999999", 400, "invalid_request"},
		{"unknown loop", "/workflow/processes?loop=77", 404, "not_found"},
		{"a revision as the loop", "/workflow/processes?loop=" + strconv.FormatInt(created.Revision.ID, 10), 404, "not_found"},
	}
	for _, c := range cases {
		response := loopCall(h, "GET", c.path, "")
		if response.Code != c.status || errorOf(t, response).Error.Code != c.code {
			t.Errorf("%s: %d %s", c.name, response.Code, response.Body.String())
		}
	}
}
