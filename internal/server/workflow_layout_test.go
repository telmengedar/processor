package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func layoutRevision(t *testing.T, h http.Handler) (string, string) {
	t.Helper()
	created := createdLoop(t, h, "Chat")
	return strconv.FormatInt(created.Revision.ID, 10), strconv.FormatInt(created.Loop.ID, 10)
}

func putLayout(h http.Handler, id, body string) *httptest.ResponseRecorder {
	return loopCall(h, "PUT", "/workflow/processes/"+id+"/layout", body)
}

func nodePositions(t *testing.T, h http.Handler, id string) map[string][2]float64 {
	t.Helper()
	read := loopCall(h, "GET", "/workflow/processes/"+id, "")
	var revision struct {
		Blueprint struct {
			Nodes []struct {
				Symbol   string `json:"symbol"`
				Position *struct {
					X float64 `json:"x"`
					Y float64 `json:"y"`
				} `json:"position"`
			} `json:"nodes"`
		} `json:"blueprint"`
	}
	if err := json.Unmarshal(read.Body.Bytes(), &revision); err != nil || len(revision.Blueprint.Nodes) == 0 {
		t.Fatalf("%v %s", err, read.Body.String())
	}
	placed := map[string][2]float64{}
	for _, node := range revision.Blueprint.Nodes {
		if node.Position != nil {
			placed[node.Symbol] = [2]float64{node.Position.X, node.Position.Y}
		}
	}
	return placed
}

func TestPuttingALayoutAnswersTheStoredPositionsAndTheRevisionReadsThemBack(t *testing.T) {
	t.Parallel()
	h := loopsHandler(&loopsGraph{workflowGraph: newWorkflowGraph()})
	id, _ := layoutRevision(t, h)
	response := putLayout(h, id, `{"positions":{"attempt":{"x":41.5,"y":-7.25},"check":{"x":0,"y":0}}}`)
	if response.Code != http.StatusOK || response.Body.String() != `{"positions":{"attempt":{"x":41.5,"y":-7.25},"check":{"x":0,"y":0}}}`+"\n" {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
	placed := nodePositions(t, h, id)
	if len(placed) != 2 || placed["attempt"] != [2]float64{41.5, -7.25} || placed["check"] != [2]float64{0, 0} {
		t.Fatalf("read back %v", placed)
	}
	cleared := putLayout(h, id, `{"positions":{}}`)
	if cleared.Code != http.StatusOK || cleared.Body.String() != `{"positions":{}}`+"\n" || len(nodePositions(t, h, id)) != 0 {
		t.Fatalf("%d %s", cleared.Code, cleared.Body.String())
	}
}

func TestPuttingALayoutThatNamesAnUnknownSymbolIsRefusedWithAnInvalidRequestCode(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g)
	id, _ := layoutRevision(t, h)
	response := putLayout(h, id, `{"positions":{"attempt":{"x":1,"y":1},"nowhere":{"x":2,"y":2}}}`)
	if response.Code != http.StatusBadRequest || errorCode(t, response) != "invalid_request" || !strings.Contains(response.Body.String(), "nowhere") || len(nodePositions(t, h, id)) != 0 {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
}

func TestPuttingALayoutOnAnOperatorManagedProcessIsRefusedWithOperatorManaged(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	first := loopsHandler(g)
	id, _ := layoutRevision(t, first)
	revision, _ := strconv.ParseInt(id, 10, 64)
	response := putLayout(loopsHandler(g, loopsRoot), id, `{"positions":{"attempt":{"x":1,"y":1}}}`)
	if response.Code != http.StatusConflict || errorCode(t, response) != "operator_managed" || g.nodes[revision].RootNodeID != loopsRoot || len(nodePositions(t, first, id)) != 0 {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
}

func TestPuttingALayoutOnAMissingProcessIsNotFound(t *testing.T) {
	t.Parallel()
	response := putLayout(loopsHandler(&loopsGraph{workflowGraph: newWorkflowGraph()}), "555", `{"positions":{"attempt":{"x":1,"y":1}}}`)
	if response.Code != http.StatusNotFound || errorCode(t, response) != "not_found" {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
}

func TestPuttingALayoutWithoutAWorkflowRootAnswersLoopsUnavailable(t *testing.T) {
	t.Parallel()
	g := newWorkflowGraph()
	p := publishedWorkflow(t, g)
	response := putLayout(workflowHandler(g, workflowToken), strconv.FormatInt(p.ProcessID, 10), `{"positions":{"attempt":{"x":1,"y":1}}}`)
	if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "loops_unavailable" {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
}

func TestPuttingAnUnreadableLayoutRequestIsRefusedBeforeTheGraphIsTouched(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g)
	id, _ := layoutRevision(t, h)
	calls := g.calls
	for name, request := range map[string]struct{ id, body string }{
		"not JSON":        {id, "nope"},
		"missing key":     {id, `{}`},
		"null positions":  {id, `{"positions":null}`},
		"null position":   {id, `{"positions":{"attempt":null}}`},
		"empty position":  {id, `{"positions":{"attempt":{}}}`},
		"only an x":       {id, `{"positions":{"attempt":{"x":5}}}`},
		"only a y":        {id, `{"positions":{"attempt":{"y":5}}}`},
		"null coordinate": {id, `{"positions":{"attempt":{"x":null,"y":1}}}`},
		"unknown field":   {id, `{"positions":{"attempt":{"x":1,"y":1}},"extra":1}`},
		"unknown subkey":  {id, `{"positions":{"attempt":{"x":1,"y":1,"z":1}}}`},
		"trailing data":   {id, `{"positions":{"attempt":{"x":1,"y":1}}} {}`},
		"non numeric id":  {"abc", `{"positions":{"attempt":{"x":1,"y":1}}}`},
		"non positive id": {"0", `{"positions":{"attempt":{"x":1,"y":1}}}`},
	} {
		response := putLayout(h, request.id, request.body)
		if response.Code != http.StatusBadRequest || errorCode(t, response) != "invalid_request" {
			t.Errorf("%s: %d %s", name, response.Code, response.Body.String())
		}
	}
	if g.calls != calls || len(nodePositions(t, h, id)) != 0 {
		t.Fatalf("graph calls %d became %d", calls, g.calls)
	}
}

func TestPuttingALayoutOnARevisionThatDoesNotLoadAnswers422InvalidRequest(t *testing.T) {
	t.Parallel()
	g := &loopsGraph{workflowGraph: newWorkflowGraph()}
	h := loopsHandler(g)
	created := createdLoop(t, h, "Chat")
	attempt := g.nodes[created.Members["attempt"]]
	attempt.Content += " "
	g.nodes[attempt.ID] = attempt
	response := putLayout(h, strconv.FormatInt(created.Revision.ID, 10), `{"positions":{"attempt":{"x":1,"y":1}}}`)
	if response.Code != http.StatusUnprocessableEntity || errorCode(t, response) != "invalid_request" {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
}
