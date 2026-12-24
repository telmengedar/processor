//go:build integration

package process

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
)

const (
	toolsHandbook    = "testdata/handbook-tools"
	groundedHandbook = "testdata/handbook-grounded"
	handbookTools    = groundedHandbook + "/tools.json"
)

func handbookFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func installHandbook(t *testing.T, o *Operator, store *operatorFixtureStore, dir string, releaseID int64) *Operator {
	t.Helper()
	ctx := context.Background()
	p := o.Profile
	document := func(path string) Member {
		body := handbookFile(t, path)
		id, err := store.CreateTaskNode(ctx, "documentation", path, p.DocumentationRoot, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = store.SetProcessContent(ctx, id, body); err != nil {
			t.Fatal(err)
		}
		return Member{ID: id, SHA256: Hash(body)}
	}
	authoring, tools := document(dir+"/authoring.txt"), document(handbookTools)
	p.Documentation = []HandbookBinding{{Role: "authoring", ID: authoring.ID, SHA256: authoring.SHA256}, {Role: "tools", ID: tools.ID, SHA256: tools.SHA256}}
	p.LocalManifest = document(dir + "/manifest.json")
	p.SourceRelease = ArtifactOrigin{Authority: "divoid-shared-online", ID: releaseID, SHA256: p.LocalManifest.SHA256}
	p.Catalogue = nil
	if err := decode(handbookFile(t, handbookTools), &p.Catalogue); err != nil {
		t.Fatal(err)
	}
	next, err := NewOperator(ctx, o.Engine, store, p, "fixture-credential", OutboundCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func handbookExample(t *testing.T, index int) Blueprint {
	t.Helper()
	examples, prose := []string{}, []string{}
	for _, line := range strings.Split(handbookFile(t, toolsHandbook+"/authoring.txt"), "\n") {
		if strings.HasPrefix(line, `{"version":2`) {
			examples = append(examples, line)
		} else {
			prose = append(prose, line)
		}
	}
	for _, key := range []string{`"version"`, `"entry"`, `"nodes"`, `"edges"`} {
		if strings.Contains(strings.Join(prose, "\n"), key) {
			t.Fatalf("the release shows a blueprint the guard does not run: %s outside the example lines", key)
		}
	}
	if len(examples) != 2 {
		t.Fatalf("the release has %d worked examples, the guard covers 2", len(examples))
	}
	var b Blueprint
	if err := decode(examples[index], &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func handbookProposal(t *testing.T, index int, parameters map[string]string) completion.Result {
	t.Helper()
	b := handbookExample(t, index)
	return taskSubmission("workflow_submission", Proposal{Outcome: "propose", TaskClass: "Follow a worked example", Examples: []string{}, Parameters: parameters, Blueprint: &b})
}

func handbookAskParameters(t *testing.T) map[string]string {
	t.Helper()
	_, stated, found := strings.Cut(handbookFile(t, toolsHandbook+"/authoring.txt"), "Its Proposal.parameters=")
	var parameters map[string]string
	if err := json.NewDecoder(strings.NewReader(stated)).Decode(&parameters); !found || err != nil {
		t.Fatal("the release states no parameters for the ask example: ", err)
	}
	return parameters
}

func TestHandbookExamplesAnswerThroughOperator(t *testing.T) {
	t.Parallel()
	for path, hash := range map[string]string{
		toolsHandbook + "/authoring.txt": "f0acaaef92bf4de398ea0599d1a16202b2ed0ccb5a9ebd4df9fdbd9ceb350dca",
		toolsHandbook + "/manifest.json": "9402afec298339a2d7c6e2b6269722f00b2a36e770743cb61b8b94d9fdb83d79",
		handbookTools:                    "1ea9127ae97096f314b081cc4bb82e53530fad06df4b62cb11bdff43e4343ff2",
	} {
		if Hash(handbookFile(t, path)) != hash {
			t.Fatalf("released bytes changed: %s", path)
		}
	}
	for _, test := range []struct{ name, source, text, value, answer string }{
		{"tool returning a number", "def run(args):\n return sum(map(ord, args['text']))", "abc", "294", "The checksum is 294."},
		{"tool returning a list", "def run(args):\n return sorted(set(args['text'].split()))", "b a b", `["a","b"]`, "The distinct words are a and b."},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			proposal := handbookProposal(t, 0, map[string]string{"task": "Instruction", "parameters.text": "Text"})
			writer, assessor := "", ""
			o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
				if len(r.Tools) == 0 {
					writer = r.Messages[1].Content
					return completion.Result{Text: test.answer}, true
				}
				switch r.Tools[0].Name {
				case "workflow_submission":
					return proposal, true
				case "assessment_submission":
					assessor = r.Messages[1].Content
				}
				return completion.Result{}, false
			})
			o = installHandbook(t, o, store, toolsHandbook, 44585)
			var tool Tool
			body, _ := json.Marshal(handbookExample(t, 0).Nodes[0].Body)
			if err := decode(string(body), &tool); err != nil {
				t.Fatal(err)
			}
			if _, err := RegisterTool(context.Background(), o.Store, o.Profile, ToolRegistration{Tool: tool, Source: test.source}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := o.admit(context.Background(), handbookExample(t, 0)); err != nil {
				t.Fatal("the tool example is not admitted: ", err)
			}
			event, err := NewTaskController(context.Background(), o).Start(context.Background(), TaskRequest{Task: "Report on the text", Parameters: map[string]any{"text": test.text}})
			if err != nil || event.Outcome != "answered" || event.Answer != test.answer {
				t.Fatalf("the tool example did not answer: %v %+v", err, event)
			}
			if !strings.Contains(writer, `"value":`+test.value) {
				t.Fatalf("the writing step did not receive the tool's value: %s", writer)
			}
			if !strings.Contains(writer, `"task":"Report on the text"`) {
				t.Fatalf("the writing step did not receive the task: %s", writer)
			}
			if !strings.Contains(assessor, `"observation":{"ok":true,"value":`+test.value+`}`) {
				t.Fatalf("the assessor did not receive the tool's observation: %s", assessor)
			}
		})
	}
	t.Run("ask", func(t *testing.T) {
		t.Parallel()
		proposal := handbookProposal(t, 1, handbookAskParameters(t))
		writer, assessments := []completion.Message{}, 0
		o, store, _ := groundingFixture(t, func(r completion.Request) (completion.Result, bool) {
			if len(r.Tools) == 0 {
				writer = r.Messages
			} else {
				switch r.Tools[0].Name {
				case "workflow_submission":
					return proposal, true
				case "assessment_submission":
					assessments++
				}
			}
			return completion.Result{}, false
		})
		o = installHandbook(t, o, store, toolsHandbook, 44585)
		if _, _, err := o.admit(context.Background(), handbookExample(t, 1)); err != nil {
			t.Fatal("the ask example is not admitted: ", err)
		}
		c := NewTaskController(context.Background(), o)
		asked, err := c.Start(context.Background(), TaskRequest{Task: "Draft an announcement; ask for the audience first.", Parameters: map[string]any{"notes": "Doors open at 10:00."}})
		if err != nil || asked.Input == nil {
			t.Fatalf("the ask example did not ask: %v %+v", err, asked)
		}
		event, err := c.Input(context.Background(), asked.TaskID, CallerAnswer{InputID: asked.Input.InputID, Answer: "residents of Ward 7"})
		if err != nil || event.Outcome != "answered" || event.Answer != groundedDraft || assessments != 1 {
			t.Fatalf("the ask example did not answer: %v %+v assessments=%d", err, event, assessments)
		}
		if len(writer) < 2 || !strings.Contains(writer[1].Content, `"notes":"Doors open at 10:00."`) || !strings.Contains(writer[1].Content, `"answer":"residents of Ward 7"`) {
			t.Fatalf("the writing step did not receive the notes and clarifications: %+v", writer)
		}
		if !slices.ContainsFunc(writer, func(m completion.Message) bool {
			return m.CallID == "original-ask-call" && strings.Contains(m.Content, "residents of Ward 7")
		}) {
			t.Fatalf("the writing step did not receive the ask round: %+v", writer)
		}
	})
}

func TestHandbookReleaseKeepsDescriptorsOffered(t *testing.T) {
	t.Parallel()
	o, store, _ := groundingFixture(t, nil)
	previous := installHandbook(t, o, store, groundedHandbook, 39356)
	published := groundedTask(t, previous)
	if published.Outcome != "answered" || published.Process == nil || published.Usage.Generations != 1 {
		t.Fatalf("no descriptor was accepted under the previous release: %+v", published)
	}
	next := installHandbook(t, previous, store, toolsHandbook, 44585)
	materials, err := next.materials(context.Background())
	if err != nil || materials["guide"] != handbookFile(t, toolsHandbook+"/authoring.txt") {
		t.Fatal("the new release is not in effect: ", err)
	}
	reused := groundedTask(t, next)
	if reused.Outcome != "answered" || reused.Process == nil || *reused.Process != *published.Process || reused.Usage.Generations != 0 {
		t.Fatalf("the accepted descriptor is no longer offered: %+v", reused)
	}
}
