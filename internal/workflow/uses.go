package workflow

import "github.com/telmengedar/processor/internal/process"

// Uses names, per declaration, the steps of a Blueprint that bind an input or supply an output, in node order and whether or not the name is declared.
type Uses struct {
	Inputs  map[string][]string `json:"inputs"`
	Outputs map[string][]string `json:"outputs"`
}

func usesOf(b process.Blueprint) Uses {
	found := Uses{Inputs: map[string][]string{}, Outputs: map[string][]string{}}
	for _, node := range b.Nodes {
		if node.Type != "process-step" {
			continue
		}
		body := bodyMap(node.Body)
		for _, name := range process.ArgumentInputs(body) {
			found.Inputs[name] = append(found.Inputs[name], node.Symbol)
		}
		if body["kind"] != "return" {
			continue
		}
		keys, _ := process.ReturnOutputKeys(body)
		for _, name := range keys {
			found.Outputs[name] = append(found.Outputs[name], node.Symbol)
		}
	}
	return found
}
