package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os/exec"
	"testing"
)

// Actual guidance-v2 projectDomain output from the helper owner's public
// authored guidance_answer fixture; see DiVoid43527 for frozen provenance.
//
//go:embed helper_guidance_v2_test.json
var actualHelperGuidance []byte

func TestActualHelperGuidanceV2Interop(t *testing.T) {
	var view guidanceInput
	if json.Unmarshal(actualHelperGuidance, &view) != nil || !view.valid() {
		t.Fatal("actual helper wire rejected")
	}
	py, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("host synthetic control unavailable")
	}
	source, e := compiledSource()
	if e != nil {
		t.Fatal(e)
	}
	program := source + `
import sys
actual=json.load(sys.stdin)
question={'customerId':3,'mgoCategory':1,'expertise':1,'country':'DE','state':'State','city':'City','latitude':0,'longitude':0}
reference={'stateAliases':{'state':'state'},'areas':[{'id':'synthetic','latitude':0,'longitude':0,'radiusKm':1}]}
scopes=scope_entries(3,question,reference)
assert [entry['row'] for entry in scopes]==list(range(1,10))
nodes=[{'id':100+i,'type':'insight','name':scopes[i]['key'],'content':content('PUBLIC SYNTHETIC',{'extractOutcome':'valid' if i==2 else 'contract-failure','consolidatedAt':'public'})} for i in range(3)]
expected=private_guidance_summary(scopes,nodes,actual)
assert expected['found'] and expected['insightId']==102 and expected['scope']['row']==3
swapped=dict(actual,skippedRows=[2,1])
try:private_guidance_summary(scopes,nodes,swapped)
except ValueError as error:assert str(error)=='guidance_mismatch'
else:raise AssertionError('equal-histogram swapped order accepted')
`
	cmd := exec.Command(py, "-I", "-c", program)
	cmd.Stdin = bytes.NewReader(actualHelperGuidance)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("actual helper interop: %v %s", e, out)
	}
}
