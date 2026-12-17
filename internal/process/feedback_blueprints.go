package process

import (
	"encoding/json"
	"strconv"
	"strings"
)

func FeedbackStructuralFixture() Blueprint {
	return feedbackBlueprint("feedback-location-fixture.json")
}

func FeedbackIngest() Blueprint {
	blueprint := feedbackBlueprint("feedback-location-reference.json")
	excluded := map[string]bool{"setup": true, "setup_code": true, "setup_apply": true, "setup_writer": true, "setup_done": true}
	nodes := []DraftNode{}
	for _, node := range blueprint.Nodes {
		if !excluded[node.Symbol] {
			if node.Symbol == "feedback_code" {
				node.Body = strings.Replace(node.Body.(string), "lambda c: initial(c)", "lambda c: initial(c, False)", 1)
			}
			nodes = append(nodes, node)
		}
	}
	edges := []DraftEdge{}
	for _, edge := range blueprint.Edges {
		if !excluded[edge.From] && !excluded[edge.To] {
			edges = append(edges, edge)
		}
	}
	blueprint.Nodes = nodes
	blueprint.Edges = edges
	return blueprint
}

func FeedbackSetup() Blueprint {
	blueprint := feedbackBlueprint("feedback-location-reference.json")
	included := map[string]bool{"data_root": true, "setup": true, "setup_code": true, "setup_apply": true, "setup_writer": true, "setup_done": true}
	nodes := []DraftNode{}
	for _, node := range blueprint.Nodes {
		if included[node.Symbol] {
			nodes = append(nodes, node)
		}
	}
	edges := []DraftEdge{}
	for _, edge := range blueprint.Edges {
		if included[edge.From] && included[edge.To] {
			edges = append(edges, edge)
		}
	}
	blueprint.Nodes = nodes
	blueprint.Edges = edges
	blueprint.Name = "Feedback memory setup"
	blueprint.Entry = "setup"
	blueprint.Inputs = map[string]Declaration{"request": {Type: "object"}}
	blueprint.MaxVisits = 3
	blueprint.MaxDispatches = 1
	return blueprint
}

func feedbackBlueprint(seed string) Blueprint {
	var blueprint Blueprint
	if err := decode(exampleText("artifacts/feedback-ingest.json"), &blueprint); err != nil {
		panic(err)
	}
	var reference, schema, categories any
	for path, target := range map[string]*any{seed: &reference, "feedback-extract-schema.json": &schema, "feedback-categories.json": &categories} {
		if err := json.Unmarshal([]byte(exampleText("artifacts/"+path)), target); err != nil {
			panic(err)
		}
	}
	encoded, _ := json.Marshal(categories)
	promptBytes, _ := json.Marshal(exampleText("artifacts/feedback-extract.md"))
	schemaBytes, _ := json.Marshal(schema)
	source := "import json\nINGEST_MAX_VISITS = " + strconv.Itoa(blueprint.MaxVisits) + "\nINGEST_MAX_DISPATCHES = " + strconv.Itoa(blueprint.MaxDispatches) + "\nEXTRACT_PROMPT = " + string(promptBytes) + "\nEXTRACT_SCHEMA = json.loads(" + strconv.Quote(string(schemaBytes)) + ")\n" + exampleText("artifacts/feedback-common.py") + "\nCATEGORY_DESCRIPTIONS = " + string(encoded) + "\n" + exampleText("artifacts/feedback-ingest.py") + "\n" + exampleText("artifacts/feedback-workflow.py")
	handlers := map[string]string{}
	for i := range blueprint.Nodes {
		node := &blueprint.Nodes[i]
		switch node.Type {
		case "process-prompt-template":
			path, ok := node.Body.(string)
			if !ok || !strings.HasPrefix(path, "asset:") {
				panic("invalid feedback prompt asset")
			}
			node.Body = exampleText("artifacts/" + strings.TrimPrefix(path, "asset:"))
		case "process-step-code":
			entry, ok := node.Body.(string)
			if !ok || !strings.HasPrefix(entry, "feedback:") {
				panic("invalid feedback code asset")
			}
			entry = strings.TrimPrefix(entry, "feedback:")
			if entry == "setup" {
				node.Body = exampleText("artifacts/feedback-common.py") + "\ndef execute(c):\n r=c.pop('reference')\n return {'mode':'result','value':{'nodes':[{'ref':'reference','type':'location-reference','key':'Location reference','name':'Location reference','content':compact(r),'skipEmbedding':True}]}}"
			} else {
				handlers[node.Symbol] = entry
			}
		case "process-step":
			body := node.Body.(map[string]any)
			if node.Symbol == "setup" {
				body["input"] = map[string]any{"reference": reference}
			}
			if contexts, ok := body["context"].([]any); ok {
				for _, value := range contexts {
					item := value.(map[string]any)
					switch item["value"] {
					case "feedback:outputSchema":
						item["value"] = schema
					}
				}
			}
		}
	}
	shared := source + "\n_FEEDBACK_OPERATIONS = {\n"
	nodes := []DraftNode{}
	for _, node := range blueprint.Nodes {
		if entry, ok := handlers[node.Symbol]; ok {
			key, _ := json.Marshal(node.Symbol)
			shared += string(key) + ": lambda c: " + entry + ",\n"
			continue
		}
		nodes = append(nodes, node)
	}
	shared += "}\ndef execute(c):\n op=c.pop('feedbackOperation')\n if not isinstance(op,str) or op not in _FEEDBACK_OPERATIONS: raise ValueError('unknown feedback operation')\n return _FEEDBACK_OPERATIONS[op](c)\ndef traversal(c): return c.get('route')"
	for i := range blueprint.Edges {
		edge := &blueprint.Edges[i]
		if _, ok := handlers[edge.From]; edge.Role == "code" && ok {
			operation := edge.From
			edge.From = "feedback_code"
			for j := range nodes {
				if nodes[j].Symbol == edge.To {
					body := nodes[j].Body.(map[string]any)
					input := body["input"].(map[string]any)
					input["feedbackOperation"] = operation
				}
			}
		}
	}
	blueprint.Nodes = append(nodes, DraftNode{Symbol: "feedback_code", Type: "process-step-code", Name: "feedback_code", Body: shared})

	return blueprint
}
