package wire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
	"github.com/telmengedar/processor/internal/workflow"
)

func parseSources(t *testing.T) map[string]*ast.File {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = file
	}
	return files
}

func carriesNonData(kind reflect.Type, path string) []string {
	switch kind.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64, reflect.String:
		return nil
	case reflect.Slice, reflect.Array:
		return carriesNonData(kind.Elem(), path+"[]")
	case reflect.Struct:
		var found []string
		for i := range kind.NumField() {
			field := kind.Field(i)
			found = append(found, carriesNonData(field.Type, path+"."+field.Name)...)
		}
		return found
	}
	return []string{path + " is a " + kind.Kind().String()}
}

func TestAReplyIsPlainData(t *testing.T) {
	t.Parallel()

	if found := carriesNonData(reflect.TypeFor[Reply](), "Reply"); len(found) != 0 {
		t.Fatalf("a reply could carry behaviour or an arbitrary value: %v", found)
	}
	if reflect.TypeFor[Reply]().NumField() == 0 {
		t.Fatal("scenario broken: Reply has no fields")
	}
}

func TestThePlainDataCheckRejectsEveryFieldThatCarriesBehaviourOrAnyValue(t *testing.T) {
	t.Parallel()

	type clean struct {
		status int
		body   []byte
		code   struct{ value string }
	}
	if found := carriesNonData(reflect.TypeFor[clean](), "clean"); len(found) != 0 {
		t.Fatalf("plain data is reported as carrying behaviour: %v", found)
	}
	probes := map[string]reflect.Type{
		"func":                reflect.TypeFor[struct{ send func() }](),
		"any":                 reflect.TypeFor[struct{ value any }](),
		"named interface":     reflect.TypeFor[struct{ failure error }](),
		"interface literal":   reflect.TypeFor[struct{ value interface{ Do() } }](),
		"chan":                reflect.TypeFor[struct{ out chan int }](),
		"map":                 reflect.TypeFor[struct{ values map[string]int }](),
		"pointer":             reflect.TypeFor[struct{ next *int }](),
		"nested any":          reflect.TypeFor[struct{ inner struct{ value any } }](),
		"slice of interfaces": reflect.TypeFor[struct{ values []any }](),
	}
	for name, probe := range probes {
		if len(carriesNonData(probe, name)) == 0 {
			t.Errorf("%s: a field that carries behaviour or an arbitrary value is not noticed", name)
		}
	}
}

func TestTheBodyListIsTheDeclaredList(t *testing.T) {
	t.Parallel()

	var got []string
	for _, decl := range parseSources(t)["wire.go"].Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE || gen.Specs[0].(*ast.TypeSpec).Name.Name != "Body" {
			continue
		}
		var collect func(expr ast.Expr)
		collect = func(expr ast.Expr) {
			if union, ok := expr.(*ast.BinaryExpr); ok {
				collect(union.X)
				collect(union.Y)
				return
			}
			got = append(got, fmt.Sprint(expr))
		}
		for _, element := range gen.Specs[0].(*ast.TypeSpec).Type.(*ast.InterfaceType).Methods.List {
			collect(element.Type)
		}
	}
	slices.Sort(got)
	want := []string{"&{workflow Catalogue}", "&{workflow Layout}", "&{workflow LoopList}", "&{workflow LoopView}", "&{workflow ProcessList}", "&{workflow Published}", "&{workflow Revision}", "&{workflow RunList}", "&{workflow RunRecord}", "&{workflow Validation}", "RunStarted", "RunStopping"}
	if !slices.Equal(got, want) {
		t.Fatalf("the shapes a workflow route may answer with are %v, want exactly %v: widening the list is a reviewed edit of the type set and of this list together", got, want)
	}
}

func TestTheCodeListIsTheDeclaredInventory(t *testing.T) {
	t.Parallel()

	var declared int
	for name, file := range parseSources(t) {
		for _, decl := range file.Decls {
			if fn, isFunc := decl.(*ast.FuncDecl); isFunc {
				ast.Inspect(fn, func(node ast.Node) bool {
					switch n := node.(type) {
					case *ast.CompositeLit:
						if fmt.Sprint(n.Type) == "Code" {
							t.Errorf("%s makes a code inside %s instead of declaring it in the list", name, fn.Name.Name)
						}
					case *ast.AssignStmt:
						for _, target := range n.Lhs {
							if _, isField := target.(*ast.SelectorExpr); isField {
								t.Errorf("%s assigns a field inside %s, but replies and codes are made only by their constructors", name, fn.Name.Name)
							}
						}
					case *ast.IncDecStmt:
						if _, isField := n.X.(*ast.SelectorExpr); isField {
							t.Errorf("%s changes a field inside %s", name, fn.Name.Name)
						}
					}
					return true
				})
				continue
			}
			gen := decl.(*ast.GenDecl)
			if gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				for _, value := range spec.(*ast.ValueSpec).Values {
					if literal, ok := value.(*ast.CompositeLit); ok && fmt.Sprint(literal.Type) == "Code" {
						declared++
					}
				}
			}
		}
	}
	cases := []struct {
		code Code
		want string
	}{
		{APIUnavailable, "workflow_api_unavailable"}, {Unauthorized, "unauthorized"}, {NotFound, "not_found"}, {InvalidRequest, "invalid_request"},
		{GraphUnavailable, "graph_unavailable"}, {ExportFailed, "export_failed"}, {RunsUnavailable, "runs_unavailable"}, {LoopsUnavailable, "loops_unavailable"},
		{LoopNameTaken, "loop_name_taken"}, {RevisionConflict, "revision_conflict"}, {OperatorManaged, "operator_managed"}, {PublicationIncomplete, "publication_incomplete"},
		{PublicationUnverified, "publication_unverified"}, {RevisionInLoop, "revision_in_loop"}, {internalError, "internal_error"}, {SandboxUnavailable, "script_sandbox_unavailable"},
	}
	if declared != len(cases) || len(codeNames) != len(cases)+1 {
		t.Fatalf("%d codes declared and %d names for %d expected plus the unset slot: a new code belongs in the design's error section and in this list", declared, len(codeNames), len(cases))
	}
	for _, c := range cases {
		if c.code.index == 0 {
			t.Errorf("%q is declared with the unset index", c.want)
		}
		if got := codeNames[c.code.index]; got != c.want {
			t.Errorf("code %d names %q, want %q", c.code.index, got, c.want)
		}
	}
	if codeNames[0] != "" {
		t.Errorf("the unset index names %q", codeNames[0])
	}
}

func TestAnUnsetCodeAnswers500InternalErrorWhateverStatusTheHandlerChose(t *testing.T) {
	t.Parallel()

	const want = `{"error":{"code":"internal_error","message":"a handler produced no error code"}}` + "\n"
	for _, status := range []int{http.StatusTeapot, http.StatusNotFound, http.StatusOK, http.StatusBadGateway, http.StatusInternalServerError} {
		var unset Code
		for name, code := range map[string]Code{"zero literal": {}, "zero variable": unset} {
			reply := Fail(status, code, "handler text")
			if reply.Status() != http.StatusInternalServerError || string(reply.Body()) != want {
				t.Errorf("%s with status %d answered %d %q, want 500 %q", name, status, reply.Status(), reply.Body(), want)
			}
		}
	}
	if reply := Fail(http.StatusNotFound, NotFound, "x"); reply.Status() != http.StatusNotFound || strings.Contains(string(reply.Body()), "internal_error") {
		t.Fatalf("a set code is answered as unset: %d %q", reply.Status(), reply.Body())
	}
}

func encoded(t *testing.T, value any) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := json.NewEncoder(&buffer).Encode(value); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestRepliesEncodeExactlyAsAResponseEncoderWould(t *testing.T) {
	t.Parallel()

	started := RunStarted{RunID: "r1", Response: process.Response{Status: "failed", Trace: []process.Trace{}, Error: &process.Error{Code: "x", Message: "<&>"}}}
	ok := OK(http.StatusAccepted, started)
	if ok.Status() != http.StatusAccepted || !bytes.Equal(ok.Body(), encoded(t, started)) {
		t.Fatalf("body %q status %d", ok.Body(), ok.Status())
	}
	catalogue := OK(http.StatusOK, workflow.NewCatalogue())
	if !bytes.Equal(catalogue.Body(), encoded(t, workflow.NewCatalogue())) {
		t.Fatal("the catalogue is not encoded as an encoder would")
	}
	fail := Fail(http.StatusBadGateway, GraphUnavailable, `a "quoted" <message>`)
	want := `{"error":{"code":"graph_unavailable","message":"a \"quoted\" \u003cmessage\u003e"}}` + "\n"
	if fail.Status() != http.StatusBadGateway || string(fail.Body()) != want {
		t.Fatalf("envelope %q status %d, want %q", fail.Body(), fail.Status(), want)
	}
}

func TestABodyThatCannotBeEncodedAnswersItsStatusWithNothing(t *testing.T) {
	t.Parallel()

	unencodable := RunStarted{Response: process.Response{Output: map[string]any{"channel": make(chan int)}}}
	if err := json.NewEncoder(&bytes.Buffer{}).Encode(unencodable); err == nil {
		t.Fatal("scenario broken: the body encodes")
	}
	reply := OK(http.StatusOK, unencodable)
	if reply.Status() != http.StatusOK || len(reply.Body()) != 0 {
		t.Fatalf("status %d body %q", reply.Status(), reply.Body())
	}
}

func TestDetailsAreEncodedOnlyWhenTheyCarryAFactAndNeverOnAnUnsetCode(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		reply  Reply
		status int
		want   string
	}{
		{"current", FailWith(http.StatusConflict, RevisionConflict, "m", Details{Current: 7}), 409, `{"error":{"code":"revision_conflict","message":"m","details":{"current":7}}}`},
		{"loop", FailWith(http.StatusConflict, RevisionInLoop, "m", Details{Loop: 5}), 409, `{"error":{"code":"revision_in_loop","message":"m","details":{"loop":5}}}`},
		{"allocated", FailWith(http.StatusBadGateway, PublicationIncomplete, "m", Details{Allocated: []int64{3, 4}}), 502, `{"error":{"code":"publication_incomplete","message":"m","details":{"allocated":[3,4]}}}`},
		{"empty details", FailWith(http.StatusConflict, LoopNameTaken, "m", Details{}), 409, `{"error":{"code":"loop_name_taken","message":"m"}}`},
		{"plain fail", Fail(http.StatusConflict, OperatorManaged, "m"), 409, `{"error":{"code":"operator_managed","message":"m"}}`},
		{"unset code", FailWith(http.StatusConflict, Code{}, "m", Details{Current: 7}), 500, `{"error":{"code":"internal_error","message":"a handler produced no error code"}}`},
	}
	for _, c := range cases {
		if c.reply.Status() != c.status || string(c.reply.Body()) != c.want+"\n" {
			t.Errorf("%s: %d %q, want %d %q", c.name, c.reply.Status(), c.reply.Body(), c.status, c.want)
		}
	}
}
