package process

import (
	"encoding/json"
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
			if node.Symbol == "start_code" {
				node.Body = strings.Replace(node.Body.(string), "def execute(c): return initial(c)", "def execute(c): return initial(c, False)", 1)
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
	source := exampleText("artifacts/feedback-common.py") + "\nCATEGORY_DESCRIPTIONS = " + string(encoded) + "\n" + exampleText("artifacts/feedback-ingest.py") + "\n" + exampleText("artifacts/feedback-workflow.py")
	instructions := strings.Split(exampleText("artifacts/feedback-extract.md"), "OUTPUT_SCHEMA_JSON:")[0]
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
				node.Body = source + "\ndef execute(c): return " + entry + "\ndef traversal(c): return c.get('route')"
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
					case "feedback:instructions":
						item["value"] = instructions
					}
				}
			}
		}
	}
	return blueprint
}
