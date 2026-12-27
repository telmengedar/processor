package workflowapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

const serverImport = "github.com/telmengedar/processor/internal/server"

func parseDir(t *testing.T, dir string, source map[string]string) map[string]*ast.File {
	t.Helper()
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.Join(dir, name)] = file
	}
	for name, text := range source {
		file, err := parser.ParseFile(fset, name, text, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		files[name] = file
	}
	return files
}

func writerHolders(files map[string]*ast.File) []string {
	var holders []string
	for _, file := range files {
		for _, decl := range file.Decls {
			name := "a package-level declaration"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				name = fn.Name.Name
			}
			found := false
			ast.Inspect(decl, func(node ast.Node) bool {
				if selector, ok := node.(*ast.SelectorExpr); ok {
					switch fmt.Sprint(selector.X) + "." + selector.Sel.Name {
					case "http.ResponseWriter", "io.Writer", "http.ResponseController", "bufio.Writer":
						found = true
					}
				}
				return true
			})
			if found {
				holders = append(holders, name)
			}
		}
	}
	slices.Sort(holders)
	return holders
}

func unwrappedRoutes(files map[string]*ast.File) []string {
	var loose []string
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || method.Sel.Name != "HandleFunc" && method.Sel.Name != "Handle" || len(call.Args) != 2 {
				return true
			}
			if wrapper, ok := call.Args[1].(*ast.CallExpr); ok && fmt.Sprint(wrapper.Fun) == "&{a serve}" {
				return true
			}
			loose = append(loose, fmt.Sprint(call.Args[0]))
			return true
		})
	}
	return loose
}

func TestOnlyTheAdapterTouchesAResponseWriterAndEveryRouteGoesThroughIt(t *testing.T) {
	t.Parallel()

	files := parseDir(t, ".", nil)
	if holders := writerHolders(files); !slices.Equal(holders, []string{"serve"}) {
		t.Fatalf("response writers are held in %v, want only the adapter serve", holders)
	}
	if loose := unwrappedRoutes(files); len(loose) != 0 {
		t.Fatalf("routes registered without the adapter: %v", loose)
	}
	mutants := map[string]string{
		"handler taking a writer":    `package workflowapi; func handle(w http.ResponseWriter, r *http.Request) {}`,
		"writer behind an alias":     `package workflowapi; type sink = http.ResponseWriter`,
		"io writer":                  `package workflowapi; func dump(w io.Writer) {}`,
		"controller":                 `package workflowapi; func flush(c *http.ResponseController) {}`,
		"writer in a closure":        `package workflowapi; func (a *api) other() http.HandlerFunc { return func(w http.ResponseWriter, r *http.Request) {} }`,
		"writer in a package var":    `package workflowapi; var out http.ResponseWriter`,
		"route without the adapter":  `package workflowapi; func wire(mux *http.ServeMux) { mux.HandleFunc("GET /workflow/x", direct) }`,
		"stock handler on the route": `package workflowapi; func wire(mux *http.ServeMux) { mux.Handle("/workflow/x", http.NotFoundHandler()) }`,
	}
	for name, source := range mutants {
		mutated := parseDir(t, ".", map[string]string{"mutant.go": source})
		if len(writerHolders(mutated)) == 1 && len(unwrappedRoutes(mutated)) == 0 {
			t.Errorf("%s: a second way to write a response is not noticed", name)
		}
	}
}

func importsOf(files map[string]*ast.File) []string {
	var imports []string
	for _, file := range files {
		for _, spec := range file.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			imports = append(imports, path)
		}
	}
	return imports
}

func TestNoPackageOfTheWorkflowAPIImportsTheServer(t *testing.T) {
	t.Parallel()

	files := parseDir(t, ".", nil)
	for name, file := range parseDir(t, "wire", nil) {
		files[name] = file
	}
	if len(importsOf(files)) == 0 {
		t.Fatal("scenario broken: no imports were read")
	}
	if slices.Contains(importsOf(files), serverImport) {
		t.Fatalf("the workflow API imports %s, so legacy any-body writers are reachable from it", serverImport)
	}
	mutant := parseDir(t, ".", map[string]string{"mutant.go": `package workflowapi; import _ "` + serverImport + `"`})
	if !slices.Contains(importsOf(mutant), serverImport) {
		t.Fatal("the import check does not see an import of the server")
	}
}

func envelopeOf(t *testing.T, status int, body []byte) (int, string, string) {
	t.Helper()
	var envelope struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("not an envelope: %s", body)
	}
	return status, envelope.Error.Code, envelope.Error.Message
}

func TestFailuresCarryTheirOwnStatusCodeAndMessage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		reply   func() (int, []byte)
		status  int
		code    string
		message string
	}{
		{"process not found", func() (int, []byte) { r := failure(workflow.ErrNotFound); return r.Status(), r.Body() }, 404, "not_found", "the process was not found"},
		{"process graph outage", func() (int, []byte) { r := failure(workflow.ErrGraphUnavailable); return r.Status(), r.Body() }, 502, "graph_unavailable", "the graph could not be read"},
		{"revision not exportable", func() (int, []byte) {
			r := failure(errors.New("member reference outside members"))
			return r.Status(), r.Body()
		}, 500, "export_failed", "the revision could not be exported"},
		{"run not found", func() (int, []byte) { r := runFailure(workflow.ErrRunNotFound); return r.Status(), r.Body() }, 404, "not_found", "the run was not found"},
		{"run graph outage", func() (int, []byte) {
			r := runFailure(errors.New("the graph could not be read"))
			return r.Status(), r.Body()
		}, 502, "graph_unavailable", "the graph could not be read"},
		{"loop not found", func() (int, []byte) { r := loopFailure(workflow.ErrLoopNotFound); return r.Status(), r.Body() }, 404, "not_found", "the loop was not found"},
		{"adoption target not found", func() (int, []byte) { r := loopFailure(workflow.ErrNotFound); return r.Status(), r.Body() }, 404, "not_found", "the process was not found"},
		{"loop name taken", func() (int, []byte) { r := loopFailure(workflow.ErrNameTaken); return r.Status(), r.Body() }, 409, "loop_name_taken", "another loop carries this name"},
		{"operator revision", func() (int, []byte) { r := loopFailure(workflow.ErrOperatorManaged); return r.Status(), r.Body() }, 409, "operator_managed", "the revision belongs to the task operator"},
		{"revision owned by a loop", func() (int, []byte) { r := loopFailure(&workflow.RevisionInLoop{Loop: 5}); return r.Status(), r.Body() }, 409, "revision_in_loop", "the revision is already a member of loop 5"},
		{"stale base", func() (int, []byte) {
			r := loopFailure(&workflow.RevisionConflict{Current: 9})
			return r.Status(), r.Body()
		}, 409, "revision_conflict", "the loop's current revision is 9"},
		{"publication stopped", func() (int, []byte) {
			r := loopFailure(&workflow.PublicationFailure{Allocated: []int64{1}})
			return r.Status(), r.Body()
		}, 502, "publication_incomplete", "the publication stopped before it was complete"},
		{"publication unverified", func() (int, []byte) {
			r := loopFailure(&workflow.PublicationFailure{Unverified: true})
			return r.Status(), r.Body()
		}, 502, "publication_unverified", "the published revision did not load"},
		{"request the loop cannot honour", func() (int, []byte) { r := loopFailure(&workflow.Rejected{Message: "no"}); return r.Status(), r.Body() }, 422, "invalid_request", "no"},
		{"graph outage on a loop", func() (int, []byte) { r := loopFailure(workflow.ErrGraphUnavailable); return r.Status(), r.Body() }, 502, "graph_unavailable", "the graph could not be read"},
		{"loops not configured", func() (int, []byte) { r := loopsUnavailable(); return r.Status(), r.Body() }, 503, "loops_unavailable", "loops need a configured workflow root"},
		{"runs not configured", func() (int, []byte) { r := runsUnavailable(); return r.Status(), r.Body() }, 503, "runs_unavailable", "run recording is not configured"},
	}
	for _, c := range cases {
		status, body := c.reply()
		gotStatus, code, message := envelopeOf(t, status, body)
		if gotStatus != c.status || code != c.code || message != c.message {
			t.Errorf("%s: %d %s %q, want %d %s %q", c.name, gotStatus, code, message, c.status, c.code, c.message)
		}
	}
}

func TestARevisionOwnedByALoopNamesTheOwnerInMachineReadableDetails(t *testing.T) {
	t.Parallel()

	reply := loopFailure(&workflow.RevisionInLoop{Loop: 5})
	want := `{"error":{"code":"revision_in_loop","message":"the revision is already a member of loop 5","details":{"loop":5}}}` + "\n"
	if reply.Status() != 409 || string(reply.Body()) != want {
		t.Errorf("%d %q, want 409 %q", reply.Status(), reply.Body(), want)
	}
}

func TestEveryAnswerDeclaresJSONContent(t *testing.T) {
	t.Parallel()

	const want = "application/json; charset=utf-8"
	configured := New("fixture", &workflow.Reader{}, nil, nil, &process.Engine{})
	cases := map[string]struct {
		handler http.Handler
		header  string
		status  int
	}{
		"unconfigured":     {New("", nil, nil, nil, nil), "", http.StatusServiceUnavailable},
		"wrong credential": {configured, "Bearer wrong", http.StatusUnauthorized},
		"body":             {configured, "Bearer fixture", http.StatusOK},
	}
	for name, c := range cases {
		request := httptest.NewRequest(http.MethodGet, "/workflow/catalogue", nil)
		request.Header.Set("Authorization", c.header)
		response := httptest.NewRecorder()
		c.handler.ServeHTTP(response, request)
		if response.Code != c.status || response.Header().Get("Content-Type") != want {
			t.Errorf("%s: %d with content type %q, want %d and %q", name, response.Code, response.Header().Get("Content-Type"), c.status, want)
		}
	}
}

func TestAProcessListWithALoopIdBeyondTheIntegerRangeIsABadRequestWhereAnUnknownLoopIsNotFound(t *testing.T) {
	t.Parallel()

	handler := New("token", &workflow.Reader{}, nil, nil, nil)
	get := func(query string) (int, string) {
		request := httptest.NewRequest(http.MethodGet, "/workflow/processes?"+query, nil)
		request.Header.Set("Authorization", "Bearer token")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		_, code, _ := envelopeOf(t, response.Code, response.Body.Bytes())
		return response.Code, code
	}
	if status, code := get("loop=5"); status != http.StatusNotFound || code != "not_found" {
		t.Fatalf("scenario broken: an unknown loop answered %d %s", status, code)
	}
	if status, code := get("loop=99999999999999999999"); status != http.StatusBadRequest || code != "invalid_request" {
		t.Fatalf("a loop id beyond the integer range answered %d %s", status, code)
	}
}

func TestTheCatalogueReportsTheDeploymentContextCeilingOrNone(t *testing.T) {
	t.Parallel()
	for ceiling, want := range map[int]string{0: `"contextBytes":"none"`, 98304: `"contextBytes":98304`} {
		request := httptest.NewRequest(http.MethodGet, "/workflow/catalogue", nil)
		request.Header.Set("Authorization", "Bearer fixture")
		response := httptest.NewRecorder()
		New("fixture", &workflow.Reader{}, nil, nil, &process.Engine{ContextBytes: ceiling}).ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), want) {
			t.Fatalf("ceiling %d: status %d, want %s in the catalogue", ceiling, response.Code, want)
		}
	}
}

func TestValidateRefusesANonPositiveBlueprintContextBytesByName(t *testing.T) {
	t.Parallel()
	const blueprint = `{"version":2,"name":"answer","entry":"done","inputs":{"message":{"type":"string"}},"outputs":{"reply":{"type":"string"}},"nodes":[{"symbol":"done","type":"process-step","name":"done","body":{"version":2,"key":"done","kind":"return","output":{"reply":"ok"}}}],"edges":[]%s}`
	handler := New("fixture", &workflow.Reader{}, nil, nil, &process.Engine{})
	for member, valid := range map[string]bool{
		``:                      true,
		`,"contextBytes":1`:     true,
		`,"contextBytes":98304`: true,
		`,"contextBytes":0`:     false,
		`,"contextBytes":null`:  false,
		`,"contextBytes":-1`:    false,
		`,"contextBytes":1.5`:   false,
		`,"contextBytes":"8"`:   false,
	} {
		request := httptest.NewRequest(http.MethodPost, "/workflow/validate", strings.NewReader(fmt.Sprintf(blueprint, member)))
		request.Header.Set("Authorization", "Bearer fixture")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		var verdict workflow.Validation
		if err := json.Unmarshal(response.Body.Bytes(), &verdict); err != nil || response.Code != http.StatusOK {
			t.Fatalf("%q: status %d body %s", member, response.Code, response.Body.String())
		}
		if verdict.Valid != valid {
			t.Fatalf("%q: valid=%v, want %v: %s", member, verdict.Valid, valid, response.Body.String())
		}
		if !valid && (verdict.Error == nil || verdict.Error.Code != "invalid_definition" || !strings.Contains(verdict.Error.Message, "contextBytes")) {
			t.Fatalf("%q: the refusal does not name the key: %s", member, response.Body.String())
		}
	}
}
