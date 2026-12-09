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
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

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

func compileProbes(t *testing.T, probes map[string]string) string {
	t.Helper()

	overlay := map[string]map[string]string{"Replace": {}}
	for name, source := range probes {
		virtual, err := filepath.Abs(name)
		if err != nil {
			t.Fatal(err)
		}
		stored := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(stored, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		overlay["Replace"][virtual] = stored
	}
	encoded, err := json.Marshal(overlay)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "overlay.json")
	if err := os.WriteFile(file, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("go", "build", "-gcflags=-e", "-overlay="+file, ".").CombinedOutput()
	if err == nil {
		t.Fatalf("the probes compiled:\n%s", output)
	}
	return string(output)
}

func TestTheCompilerRefusesEveryWayAroundTheWireShapes(t *testing.T) {
	t.Parallel()

	const head = "package workflowapi\n\nimport (\n\t\"github.com/telmengedar/processor/internal/process\"\n\t\"github.com/telmengedar/processor/internal/server/workflowapi/wire\"\n)\n\n"
	cases := []struct{ file, source, refusal string }{
		{"probe_body.go", head + "type loose struct{ value any }\n\nfunc looseBody() wire.Reply { return wire.OK(200, loose{}) }\n", "loose does not satisfy wire.Body"},
		{"probe_engine.go", head + "func engineBody() wire.Reply { return wire.OK(200, process.Response{}) }\n", "process.Response does not satisfy wire.Body"},
		{"probe_map.go", head + "func mapBody() wire.Reply { return wire.OK(200, map[string]any{\"error\": 1}) }\n", "does not satisfy wire.Body"},
		{"probe_field.go", head + "func rewrite(r wire.Reply) wire.Reply { r.status = 418; return r }\n", "r.status undefined"},
		{"probe_literal.go", head + "func forged() wire.Reply { return wire.Reply{418, nil} }\n", "implicit assignment to unexported field"},
		{"probe_code.go", head + "func teapot() wire.Reply { return wire.Fail(418, \"teapot\", \"\") }\n", "cannot use \"teapot\" (untyped string constant) as wire.Code"},
		{"probe_forged.go", head + "func forgedCode() wire.Reply { return wire.Fail(418, wire.Code{7}, \"\") }\n", "implicit assignment to unexported field index in struct literal of type wire.Code"},
		{"probe_shadow.go", head + "func shadow() wire.Reply { reply := struct{ code string }{\"teapot\"}; return reply }\n", "cannot use reply"},
	}
	probes := map[string]string{}
	for _, c := range cases {
		probes[c.file] = c.source
	}
	output := compileProbes(t, probes)
	for _, c := range cases {
		found := false
		for _, line := range strings.Split(output, "\n") {
			if strings.Contains(line, c.file) && strings.Contains(line, c.refusal) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: the compiler no longer refuses %q:\n%s", c.file, c.refusal, output)
		}
	}
	if _, err := os.Stat("probe_body.go"); err == nil {
		t.Fatal("a probe was written into the package")
	}
}

func TestEveryAnswerDeclaresJSONContent(t *testing.T) {
	t.Parallel()

	const want = "application/json; charset=utf-8"
	configured := New("fixture", &workflow.Reader{}, nil, nil, nil)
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
