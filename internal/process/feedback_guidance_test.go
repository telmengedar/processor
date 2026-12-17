package process

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type guidanceGraph struct {
	*draftGraph
	rows      []GraphListNode
	queries   []GraphListQuery
	scopes    []GraphReadScope
	fail      int
	reference string
}

func (g *guidanceGraph) ListGraph(_ context.Context, s GraphReadScope, q GraphListQuery) (GraphListResult, error) {
	g.queries = append(g.queries, q)
	g.scopes = append(g.scopes, s)
	if g.fail == len(g.queries) {
		return GraphListResult{}, fmt.Errorf("synthetic listing failure")
	}
	rows := g.rows
	if q.Type == "location-reference" {
		rows = []GraphListNode{{ID: 50, Type: "location-reference", Name: "Location reference", Content: g.reference}}
	}
	return GraphListResult{Nodes: rows, Count: len(rows)}, nil
}

// TestFeedbackGuidanceNative checks the complete read-only lookup through the engine.
func TestFeedbackGuidanceNative(t *testing.T) {
	python := sandboxPython(t)
	c := "Insight Customer 90001"
	k := c + " | Job category 17"
	reference := exampleText("artifacts/feedback-location-fixture.json")
	makeRow := func(id int64, key, outcome string) GraphListNode {
		return GraphListNode{ID: id, Type: "insight", Name: key + " — synthetic", Content: "Für Jobs gilt:\n- Prüfe den Nachweis.\n\nFields\nextractOutcome: " + fmt.Sprintf("%q", outcome) + "\nconsolidatedAt: \"2026-12-17T10:00:00Z\""}
	}
	names := []string{"G1", "G2", "G3", "G4", "G5", "all-markers", "recovered", "duplicate", "unsent", "tenth", "reference-error", "insight-error", "no-coordinates", "expertise-zero", "category-missing", "alias"}
	rowCases := map[string]int{}
	for row := 1; row <= 9; row++ {
		for _, kind := range []string{"select", "marker"} {
			name := fmt.Sprintf("%s-row-%d", kind, row)
			names = append(names, name)
			rowCases[name] = row
		}
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			g := &guidanceGraph{draftGraph: &draftGraph{nodes: map[int64]loop.Anchor{}}, reference: reference, rows: []GraphListNode{makeRow(33, c, "valid"), makeRow(34, k, "valid")}}
			question := map[string]any{"customerId": 90001, "mgoCategory": 17, "expertise": 1, "country": "DE", "state": "Bayern", "city": "Gersthofen", "latitude": 48.4240, "longitude": 10.8730}
			wantFound := true
			wantRow := 8
			wantID := 34
			skipped := 0
			expectedSkipped := []any{}
			failed := false
			switch name {
			case "G2":
				question["mgoCategory"] = 16
				question["expertise"] = 2
				question["state"] = "Nordrhein-Westfalen"
				question["city"] = "Köln"
				question["latitude"] = 50.9375
				question["longitude"] = 6.9603
				g.rows = g.rows[:1]
				wantRow = 9
				wantID = 33
			case "G3":
				question["expertise"] = 3
				question["state"] = "Hessen"
				question["city"] = "Frankfurt am Main"
				question["latitude"] = 50.1109
				question["longitude"] = 8.6821
			case "G4":
				question["customerId"] = 99999
				g.rows = []GraphListNode{}
				wantFound = false
			case "G5":
				g.rows[1] = makeRow(34, k, "contract-failure")
				wantRow = 9
				wantID = 33
				skipped = 1
			case "all-markers":
				g.rows[0] = makeRow(33, c, "contract-failure")
				g.rows[1] = makeRow(34, k, "contract-failure")
				wantFound = false
				skipped = 2
			case "recovered":
				g.rows[1] = makeRow(34, k, "valid")
			case "duplicate":
				g.rows = append(g.rows, makeRow(35, k, "valid"))
				failed = true
			case "unsent":
				g.rows = append(g.rows, makeRow(35, "Insight Customer 2", "valid"))
				failed = true
			case "tenth":
				for i := 0; i < 8; i++ {
					g.rows = append(g.rows, makeRow(int64(40+i), k, "valid"))
				}
				failed = true
			case "reference-error":
				g.fail = 1
				failed = true
			case "insight-error":
				g.fail = 2
				failed = true
			case "alias":
				question["state"] = "BY"
			case "expertise-zero":
				question["expertise"] = 0
			case "category-missing":
				delete(question, "mgoCategory")
				g.rows = g.rows[:1]
				wantRow = 9
				wantID = 33
			case "no-coordinates":
				delete(question, "latitude")
				delete(question, "longitude")
			}
			if row, ok := rowCases[name]; ok {
				e := k + " | Expertise 1"
				city := " | City de / bayern / gersthofen"
				area := " | Area augsburg"
				state := " | Region de / bayern"
				keys := []string{e + city, e + area, e + state, e, k + city, k + area, k + state, k, c}
				g.rows = []GraphListNode{}
				if strings.HasPrefix(name, "select") {
					for n := 9; n >= row; n-- {
						g.rows = append(g.rows, makeRow(int64(100+n), keys[n-1], "valid"))
					}
					wantRow = row
					wantID = 100 + row
				} else {
					g.rows = append(g.rows, makeRow(int64(100+row), keys[row-1], "contract-failure"))
					skipped = 1
					expectedSkipped = []any{map[string]any{"row": float64(row), "reason": "contract-failure"}}
					if row == 9 {
						wantFound = false
					} else {
						g.rows = append(g.rows, makeRow(33, c, "valid"))
						wantRow = 9
						wantID = 33
					}
				}
			} else if skipped > 0 {
				expectedSkipped = []any{map[string]any{"row": float64(8), "reason": "contract-failure"}}
				if skipped == 2 {
					expectedSkipped = append(expectedSkipped, map[string]any{"row": float64(9), "reason": "contract-failure"})
				}
			}

			pub, err := Import(context.Background(), g, FeedbackGuidance())
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			model := completionModel(func(context.Context, completion.Request) (completion.Result, error) {
				calls++
				return completion.Result{}, fmt.Errorf("unexpected model")
			})
			result := (&Engine{Graph: g, Python: python, Model: model}).Run(context.Background(), Request{ProcessID: pub.ProcessID, Arguments: map[string]any{"question": question}})
			if calls != 0 {
				t.Fatal("model invoked")
			}
			expectedReads := 2
			if name == "reference-error" {
				expectedReads = 1
			}
			if len(g.queries) != expectedReads {
				t.Fatalf("reads %d want %d: %+v", len(g.queries), expectedReads, result)
			}
			first := g.queries[0]
			if first.Type != "location-reference" || first.Name == nil || *first.Name != "Location reference" || first.Path != nil || first.IncludeEdges || g.scopes[0].MaxNodes != 1 {
				t.Fatal(first, g.scopes)
			}
			if len(g.queries) == 2 {
				q := g.queries[1]
				if q.Type != "insight" || q.Path == nil || q.Name != nil || q.IncludeEdges || g.scopes[1].MaxNodes != 9 {
					t.Fatal(q, g.scopes)
				}
				if name == "G1" || name == "alias" {
					e := k + " | Expertise 1"
					city := " | City de / bayern / gersthofen"
					area := " | Area augsburg"
					state := " | Region de / bayern"
					keys := []string{e + city, e + area, e + state, e, k + city, k + area, k + state, k, c}
					terms := []string{}
					for _, key := range keys {
						for _, term := range []string{key, key + " — %"} {
							raw, _ := json.Marshal(term)
							terms = append(terms, string(raw))
						}
					}
					want := "[type:insight,name:" + strings.Join(terms, "|") + "]"
					if *q.Path != want {
						t.Fatalf("query got %s want %s", *q.Path, want)
					}
				}
				if !strings.HasPrefix(*q.Path, "[type:insight,name:\"Insight Customer ") {
					t.Fatal(*q.Path)
				}
				for _, s := range g.scopes {
					if s.Root != pub.Members["data_root"] || s.ResultBytes == nil || *s.ResultBytes != 65536 {
						t.Fatal(s)
					}
				}
			}
			if failed {
				if result.Status == "completed" || len(result.Output) != 0 {
					t.Fatalf("expected fail closed %+v", result)
				}
				return
			}
			if result.Status != "completed" || result.Error != nil {
				t.Fatalf("%+v", result)
			}
			raw, _ := json.Marshal(result.Output["answer"])
			var answer map[string]any
			if err = json.Unmarshal(raw, &answer); err != nil {
				t.Fatal(err)
			}
			if answer["found"] != wantFound || len(answer["skipped"].([]any)) != skipped {
				t.Fatal(answer)
			}
			if wantFound {
				scope := answer["scope"].(map[string]any)
				if scope["row"] != float64(wantRow) || scope["label"] != "synthetic" || answer["insightId"] != float64(wantID) || answer["text"] != "Für Jobs gilt:\n- Prüfe den Nachweis." || answer["consolidatedAt"] != "2026-12-17T10:00:00Z" {
					t.Fatal(answer)
				}
			}
			expected := map[string]any{"found": wantFound, "skipped": expectedSkipped}
			if wantFound {
				expected["scope"] = map[string]any{"row": float64(wantRow), "label": "synthetic"}
				expected["text"] = "Für Jobs gilt:\n- Prüfe den Nachweis."
				expected["consolidatedAt"] = "2026-12-17T10:00:00Z"
				expected["insightId"] = float64(wantID)
			}
			if len(result.Output) != 1 || !reflect.DeepEqual(answer, expected) {
				t.Fatalf("exact output mismatch got %+v want %+v", answer, expected)
			}

		})
	}
}
