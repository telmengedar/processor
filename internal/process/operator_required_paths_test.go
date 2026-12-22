package process

import (
	"testing"
)

func TestNestedReservedKeysRemainData(t *testing.T) {
	parameters := map[string]any{"task": "Inner task", "parameters": map[string]any{"text": "Inner nested text"}, "principalId": 999, "approval": true}
	scope := &taskScope{request: TaskRequest{Task: "Outer task", Parameters: parameters}}
	arguments := scope.arguments()
	if missing, err := requiredInput(map[string]string{"task": "Outer task", "parameters.task": "Inner task", "parameters.parameters.text": "Nested text", "parameters.principalId": "Data only", "parameters.approval": "Data only"}, arguments); missing != "" || err != nil {
		t.Fatal(missing, err)
	}
	if len(arguments) != 2 || arguments["task"] != "Outer task" || hashJSON(arguments["parameters"]) != hashJSON(parameters) {
		t.Fatal("inner data changed canonical envelope", arguments)
	}
	arguments["sentinel"] = true
	if scope.arguments()["sentinel"] != true {
		t.Fatal("preflight and execution rebuilt different argument objects")
	}
}
