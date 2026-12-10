package glossary_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestGlossaryHashSurvivesNativeGoJSONHops(t *testing.T) {
	raw, err := os.ReadFile("candidate.json")
	if err != nil {
		t.Fatal(err)
	}
	var blueprint process.Blueprint
	if err = json.Unmarshal(raw, &blueprint); err != nil {
		t.Fatal(err)
	}
	var source string
	for _, node := range blueprint.Nodes {
		if node.Symbol == "code_glossary" {
			source = node.Body.(string)
		}
	}
	if source == "" {
		t.Fatal("glossary hook missing")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	python := process.Python{}
	ctx := context.Background()
	fixtureSource := `import json,sys
r=json.load(sys.stdin)
sys.path.insert(0,r['path'])
import test_graph as fixture
args,observations,_=fixture.fixture(customer=r['customer'])
empty={'ok':True,'value':[]}
state=fixture.base.execute('code_memory',{'job':empty,'customer':empty,'analog':empty,'jobRef':args['jobRef'],'currentJob':None,'currentCustomer':None})
ordered=[observations[(term['term'],scope)] for term in args['jobRef']['glossary']['terms'] for scope in ('general','customer') if term[scope] is not None]
print(json.dumps({'args':args,'state':state,'observations':ordered,'instruction':fixture.base.members()['glossary_init']['body']['input']['instruction']}))
`
	call := func(t *testing.T, state, args map[string]any, operation string, extra map[string]any) map[string]any {
		t.Helper()
		input := map[string]any{}
		for key, value := range state {
			input[key] = value
		}
		input["jobRef"], input["caseRefs"], input["operation"] = args["jobRef"], args["caseRefs"], operation
		for key, value := range extra {
			input[key] = value
		}
		value, runErr := python.Run(ctx, source+`
import sys
request=json.load(sys.stdin)
reverse=request.pop('reverse',False)
def reordered(value):
    if isinstance(value,dict):
        return {key:reordered(value[key]) for key in reversed(list(value))}
    if isinstance(value,list):
        return [reordered(item) for item in value]
    return value
if reverse:
    request=reordered(request)
print(json.dumps(execute(request),ensure_ascii=False,separators=(',',':')))
`, input)
		if runErr != nil {
			t.Fatal(runErr)
		}
		return value.(map[string]any)["value"].(map[string]any)
	}
	for _, customer := range []bool{false, true} {
		name := "general"
		if customer {
			name = "general_and_customer"
		}
		t.Run(name, func(t *testing.T) {
			value, fixtureErr := python.Run(ctx, fixtureSource, map[string]any{"path": cwd, "customer": customer})
			if fixtureErr != nil {
				t.Fatal(fixtureErr)
			}
			fixture := value.(map[string]any)
			args := fixture["args"].(map[string]any)
			state := call(t, fixture["state"].(map[string]any), args, "init", map[string]any{"instruction": fixture["instruction"]})
			for _, observation := range fixture["observations"].([]any) {
				if state["route"] != "lookup" {
					t.Fatal("lookup stopped before all observations")
				}
				state = call(t, state, args, "admit", map[string]any{"observation": observation})
			}
			if state["route"] != "ready" {
				t.Fatal("admission positive control failed")
			}
			for _, reverse := range []bool{false, true} {
				guard := call(t, state, args, "guard", map[string]any{"reverse": reverse})
				if guard["route"] != "ready" {
					t.Fatalf("unchanged context rejected after native Go JSON hop; reversed keys=%v", reverse)
				}
			}
			glossary := state["memoryStatus"].(map[string]any)["glossary"].(map[string]any)
			entry := glossary["entries"].([]any)[0].(map[string]any)
			entry["definition"] = entry["definition"].(string) + " changed meaning"
			if call(t, state, args, "guard", nil)["route"] != "fail" {
				t.Fatal("changed definition passed integrity guard")
			}
		})
	}
}
