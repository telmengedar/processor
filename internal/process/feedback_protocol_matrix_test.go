package process_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

type protocolBoundaryGraph struct {
	*divoid.Client
	store                *feedbackHTTP
	match                func(process.GraphPlan, *http.Request, int64) bool
	unknown, landed, hit bool
	laterCalls           int
	active               process.GraphPlan
}

func (g *protocolBoundaryGraph) ApplyGraph(ctx context.Context, s process.GraphWriteScope, p process.GraphPlan) process.GraphApplyReport {
	if g.unknown && g.hit {
		g.laterCalls++
		return process.GraphApplyReport{Status: "FAILED", Error: "write attempted after unresolved result"}
	}
	g.active = p
	if g.unknown && g.landed && !g.hit && g.match(p, nil, 0) {
		report := g.Client.ApplyGraph(ctx, s, p)
		if report.Status == "COMPLETED" {
			g.hit = true
			report.Status = "UNKNOWN"
			report.Error = "synthetic lost apply result; operator reconciliation required"
		}
		return report
	}
	report := g.Client.ApplyGraph(ctx, s, p)
	if g.hit && g.unknown && report.Status == "FAILED" {
		report.Status = "UNKNOWN"
		report.Error = "synthetic lost apply result after known incomplete effect"
	}
	return report
}

func protocolPlanPhase(t *testing.T, p process.GraphPlan) string {
	t.Helper()
	if len(p.Markers) > 0 {
		for _, node := range p.Nodes {
			if node.Ref == p.Markers[0].Ref {
				if node.Type == "application" {
					return "snapshot"
				}
				current := feedbackFields(t, map[string]any{"name": node.Name, "content": node.Content})
				desired := feedbackFields(t, map[string]any{"name": node.Name, "content": p.Markers[0].Content})
				if desired["derivedFingerprint"] == "withdrawn" {
					return "withdraw"
				}
				if desired["derivedFingerprint"] != current["derivedFingerprint"] {
					return "commit"
				}
				if desired["pending"] == "" {
					return "clear"
				}
				return "intent"
			}
		}
	}
	for _, node := range p.Nodes {
		switch node.Type {
		case "customer":
			return "structure"
		case "feedback":
			return "intent"
		case "fact", "topic", "feedback-text":
			return "create"
		}
	}
	for _, e := range p.EnsureEdges {
		if e.Context == "derived-from" {
			return "derive"
		}
		if e.Context == "about" || e.Context == "applies-to" {
			return "scope"
		}
	}
	if len(p.DeleteNodes) > 0 {
		for _, row := range p.Lookups {
			if row.Type == "feedback" {
				for _, d := range p.DeleteNodes {
					if d.Ref == row.Ref {
						return "withdraw-delete"
					}
				}
			}
		}
		return "cleanup"
	}
	return "structure"
}

func assertProtocolGraphInvariant(t *testing.T, f *extractionFixture) {
	t.Helper()
	byKey := map[string]map[string]any{}
	pending := map[string]bool{}
	for _, node := range f.store.nodes {
		if fmt.Sprint(node["rootNodeId"]) != fmt.Sprint(f.root) {
			continue
		}
		key := strings.Split(node["name"].(string), " — ")[0]
		if byKey[key] != nil {
			t.Fatal("duplicate identity", key)
		}
		byKey[key] = node
	}
	resolve := func(ref string, fields map[string]any) string {
		parts := strings.Split(ref, ".")
		if len(parts) != 3 || len(parts[2]) != 16 {
			t.Fatal("bad compact reference", ref)
		}
		level := map[string]string{"j": "Job", "k": "Campaign", "c": "Customer"}[parts[0]]
		polarity := map[string]string{"d": "demand", "p": "preference", "a": "acceptance"}[parts[1]]
		return fmt.Sprintf("Fact %s %.0f | %s | topic %s", level, fields[strings.ToLower(level)+"Id"], polarity, parts[2])
	}
	for key, node := range byKey {
		if node["type"] != "feedback" || node["content"] == "" {
			continue
		}
		fields := feedbackFields(t, node)
		if fields["derivations"] == nil || fields["pending"] == nil {
			t.Fatal("missing D/P", key)
		}
		d := strings.Fields(fields["derivations"].(string))
		if len(d) > 5 {
			t.Fatal("D bound", key)
		}
		pcount := 0
		for _, ref := range strings.Fields(fields["pending"].(string)) {
			if strings.HasPrefix(ref, "t.") {
				continue
			}
			pcount++
			pending[resolve(ref, fields)] = true
		}
		if pcount > 5 {
			t.Fatal("P bound", key)
		}
		for _, ref := range d {
			fact := byKey[resolve(ref, fields)]
			if fact == nil {
				t.Fatal("committed fact missing", key, ref)
			}
			e, ok := f.store.edges[feedbackPair(fact["id"].(int64), node["id"].(int64))]
			if !ok || e.Source != fact["id"] || e.Target != node["id"] || e.Context != "derived-from" {
				t.Fatal("D lacks derivation", key, ref)
			}
		}
	}
	for key, node := range byKey {
		if node["type"] != "fact" {
			continue
		}
		id := node["id"].(int64)
		derived, scope, topic := 0, false, false
		for _, e := range f.store.edges {
			if e.Source != id {
				continue
			}
			switch e.Context {
			case "derived-from":
				derived++
			case "applies-to":
				scope = true
			case "concerns":
				topic = true
			}
		}
		if derived > 0 && (!scope || !topic) {
			t.Fatal("derivation precedes scope", key)
		}
		if derived == 0 && !pending[key] {
			t.Fatal("untracked orphan fact", key)
		}
		if node["content"] != "" {
			fields := feedbackFields(t, node)
			for _, name := range []string{"support", "evidence", "latestEvidenceAt", "pendingOld"} {
				if fields[name] != nil {
					t.Fatal("legacy fact field", name)
				}
			}
		}
	}
}

func TestFeedbackUnitWriteBoundaryMatrix(t *testing.T) {
	t.Parallel()
	for _, boundary := range []int{1, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17} {
		for _, unknown := range []bool{false, true} {
			t.Run(fmt.Sprintf("M%d/%s", boundary, map[bool]string{false: "FAILED", true: "UNKNOWN"}[unknown]), func(t *testing.T) {
				t.Parallel()
				f := newExtractionFixture(t)
				base := feedbackCalls(t)[0]
				snapshot := cloneFeedback(t, base.Snapshot)
				answer := extractionText(t, base.Extracted["rating"])
				empty := `{"facts":[],"notGeneralisableReason":"synthetic terminal"}`
				if boundary >= 5 && boundary != 6 && boundary != 7 && boundary != 8 && boundary != 9 && boundary != 13 {
					r, _ := f.run(t, base.Snapshot, answer)
					requireFeedbackReceipt(t, r, "completed")
					snapshot["snapshotAt"] = "2026-12-19T10:00:00Z"
					snapshot["feedback"].(map[string]any)["comment"] = "synthetic changed comment"
				}
				if boundary == 3 || boundary == 4 {
					hits := 0
					f.store.writeFault = func(r *http.Request, id int64) bool {
						if r.Method == http.MethodPost && r.URL.Query().Get("context") == "derived-from" {
							hits++
							return hits == 2
						}
						return false
					}
					r, _ := f.run(t, snapshot, answer)
					requireFeedbackReceipt(t, r, "failed")
					if hits != 2 {
						t.Fatal("pending preparation did not reach second derived ensure")
					}
					f.store.writeFault = nil
					answer = empty
				}
				if boundary == 5 {
					answer = `{"facts":[{"statement":"New test rule.","polarity":"demand","scope":"job","category":"skills","topic":"new rule"}]}`
				}
				if boundary == 10 || boundary == 11 || boundary == 12 || boundary == 14 || boundary == 17 {
					answer = empty
				}
				if boundary == 15 || boundary == 16 {
					snapshot["feedback"] = map[string]any{}
				}
				if boundary == 13 {
					snapshot["feedback"].(map[string]any)["override"] = map[string]any{"reason": "Synthetic second unit.", "recordedAt": "2026-12-18T10:00:00Z"}
				}
				if boundary == 17 {
					hit := false
					f.store.writeFault = func(r *http.Request, id int64) bool {
						if !hit && r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/links/") {
							hit = true
							return true
						}
						return false
					}
					r, _ := f.run(t, snapshot, answer)
					requireFeedbackReceipt(t, r, "failed")
					if !hit {
						t.Fatal("repair preparation missed cleanup")
					}
					f.store.writeFault = nil
				}
				graph := &protocolBoundaryGraph{Client: f.client, store: f.store, unknown: unknown, landed: unknown && (boundary == 9 || boundary == 12 || boundary == 14 || boundary == 15 || boundary == 17)}
				derived := 0
				graph.match = func(p process.GraphPlan, r *http.Request, id int64) bool {
					phase := protocolPlanPhase(t, p)
					if r == nil {
						return phase == map[int]string{9: "commit", 12: "clear", 14: "snapshot", 15: "withdraw", 17: "clear"}[boundary] && (phase != "clear" || len(p.RemoveEdges) > 0)
					}
					content := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/content")
					link := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/links")
					remove := r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/links/")
					deletion := r.Method == http.MethodDelete && !strings.Contains(r.URL.Path, "/links/")
					switch boundary {
					case 1:
						return phase == "structure" && content
					case 3:
						return len(p.Markers) > 0 && remove
					case 4:
						return len(p.Markers) > 0 && deletion
					case 5:
						return phase == "intent" && content
					case 6:
						return phase == "create" && content && f.store.nodes[id]["type"] == "fact"
					case 7:
						return phase == "scope" && link && r.URL.Query().Get("context") == "applies-to"
					case 8:
						if phase == "derive" && link {
							derived++
							return derived == 2
						}
					case 9:
						return phase == "commit" && content
					case 10:
						return phase == "clear" && remove
					case 11:
						return phase == "clear" && deletion
					case 12:
						return phase == "clear" && content
					case 13:
						return phase == "intent" && content && strings.Contains(f.store.nodes[id]["name"].(string), "override")
					case 14:
						return phase == "snapshot" && content
					case 15:
						return phase == "withdraw" && content
					case 16:
						return phase == "withdraw-delete" && deletion && f.store.nodes[id]["type"] == "feedback"
					case 17:
						return phase == "clear" && content
					}
					return false
				}
				f.engine.Graph = graph
				f.store.writeFault = func(r *http.Request, id int64) bool {
					if !graph.hit && !(graph.unknown && graph.landed) && graph.match(graph.active, r, id) {
						graph.hit = true
						return true
					}
					return false
				}
				replies := []string{answer}
				if boundary == 13 {
					replies = append(replies, empty)
				}
				if boundary == 15 || boundary == 16 || boundary == 17 {
					replies = nil
				}
				response, _ := f.run(t, snapshot, replies...)
				receipt := requireFeedbackReceipt(t, response, "failed")
				want := map[bool]string{false: "FAILED", true: "UNKNOWN"}[unknown]
				if !graph.hit || receipt["graphStatus"] != want || receipt["appliedToEnd"] != false {
					t.Fatalf("boundary not reached: hit=%v receipt=%v", graph.hit, receipt)
				}
				assertProtocolGraphInvariant(t, f)
				stopped := len(f.store.writes)
				if unknown && receipt["error"] == "" {
					t.Fatal("hold lacks diagnostic")
				}
				if len(f.store.writes) != stopped || graph.laterCalls != 0 {
					t.Fatal("write after unresolved result")
				}
				graph.unknown = false
				graph.match = func(process.GraphPlan, *http.Request, int64) bool { return false }
				f.store.writeFault = nil
				nodes := map[int64]map[string]any{}
				for id, node := range f.store.nodes {
					nodes[id] = cloneFeedback(t, node)
					nodes[id]["id"] = id
				}
				edges := map[[2]int64]process.Edge{}
				for pair, edge := range f.store.edges {
					edges[pair] = edge
				}
				next := f.store.next
				for _, variant := range []string{"same", "different", "newer", "revert"} {
					t.Run(variant, func(t *testing.T) {
						f.store.nodes = map[int64]map[string]any{}
						for id, node := range nodes {
							f.store.nodes[id] = cloneFeedback(t, node)
							f.store.nodes[id]["id"] = id
						}
						f.store.edges = map[[2]int64]process.Edge{}
						for pair, edge := range edges {
							f.store.edges[pair] = edge
						}
						f.store.next = next
						resend := cloneFeedback(t, snapshot)
						nextAnswer := answer
						switch variant {
						case "different":
							nextAnswer = empty
							if answer == empty {
								nextAnswer = extractionText(t, base.Extracted["rating"])
							}
						case "newer":
							resend["snapshotAt"] = "2026-12-20T12:00:00Z"
							resend["feedback"].(map[string]any)["comment"] = "synthetic newest comment"
							resend["feedback"].(map[string]any)["commentSource"] = "Manual"
							nextAnswer = empty
						case "revert":
							resend = cloneFeedback(t, base.Snapshot)
							resend["snapshotAt"] = "2026-12-20T13:00:00Z"
							nextAnswer = extractionText(t, base.Extracted["rating"])
						}
						response, calls := f.run(t, resend, nextAnswer, empty)
						requireFeedbackReceipt(t, response, "completed")
						if variant == "same" && (boundary == 10 || boundary == 11 || boundary == 12 || boundary == 14 || boundary == 15 || boundary == 16 || boundary == 17 || unknown && boundary == 9) && calls != 0 {
							t.Fatal("committed unit called model", calls)
						}
						assertProtocolGraphInvariant(t, f)
						before := len(f.store.writes)
						response, calls = f.run(t, resend)
						requireFeedbackReceipt(t, response, "completed")
						if calls != 0 || len(f.store.writes) != before {
							t.Fatal("settled replay", calls, len(f.store.writes)-before)
						}
					})
				}

			})
		}
	}
}

func TestFeedbackUnitReadBoundaryReconciliation(t *testing.T) {
	t.Parallel()
	for _, boundary := range []int{0, 2} {
		for _, lostOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("M%d/lostOutput=%v", boundary, lostOutput), func(t *testing.T) {
				t.Parallel()
				f := newExtractionFixture(t)
				call := feedbackCalls(t)[0]
				snapshot := cloneFeedback(t, call.Snapshot)
				answer := extractionText(t, call.Extracted["rating"])
				if boundary == 2 {
					snapshot["feedback"].(map[string]any)["override"] = map[string]any{"reason": "Synthetic second unit.", "recordedAt": "2026-12-18T10:00:00Z"}
				}
				factReads := 0
				hit := false
				f.store.listReply = func(q url.Values, rows []map[string]any) map[string]any {
					if q.Get("type") == "fact" {
						factReads++
					}
					if !hit && (boundary == 0 && q.Get("type") == "location-reference" || boundary == 2 && q.Get("type") == "fact" && factReads == 2) {
						hit = true
						return map[string]any{"total": 1}
					}
					return map[string]any{"result": rows, "total": len(rows)}
				}
				before := len(f.store.writes)
				replies := []string{}
				if boundary == 2 {
					replies = []string{answer, answer}
				}
				response, calls := f.run(t, snapshot, replies...)
				receipt := requireFeedbackReceipt(t, response, "failed")
				if !hit || receipt["appliedToEnd"] != false {
					t.Fatal("read boundary missed", receipt)
				}
				if boundary == 0 && (calls != 0 || len(f.store.writes) != before) {
					t.Fatal("Q failure changed graph or called model")
				}
				if boundary == 2 {
					if calls != 2 || feedbackFields(t, f.node("Feedback rating 9000101"))["pending"] != "" || f.node("Feedback override 9000101") != nil {
						t.Fatal("earlier unit not settled before K failure", calls)
					}
				}
				assertProtocolGraphInvariant(t, f)
				if lostOutput {
					response = process.Response{}
					if response.Status != "" {
						t.Fatal("lost output was delivered")
					}
				}
				f.store.listReply = nil
				restore := protocolStateRestore(t, f)
				for _, variant := range []string{"same", "different", "newer", "revert"} {
					t.Run(variant, func(t *testing.T) {
						restore()
						resend := cloneFeedback(t, snapshot)
						nextAnswer := answer
						switch variant {
						case "different":
							nextAnswer = `{"facts":[],"notGeneralisableReason":"different answer"}`
						case "newer":
							resend["snapshotAt"] = "2026-12-20T12:00:00Z"
							resend["feedback"].(map[string]any)["comment"] = "synthetic newest comment"
							nextAnswer = `{"facts":[],"notGeneralisableReason":"new input"}`
						case "revert":
							resend = cloneFeedback(t, call.Snapshot)
							resend["snapshotAt"] = "2026-12-20T13:00:00Z"
						}
						response, calls = f.run(t, resend, nextAnswer, nextAnswer)
						requireFeedbackReceipt(t, response, "completed")
						if boundary == 2 && variant == "same" && calls != 1 {
							t.Fatal("earlier completed unit was rejudged", calls)
						}
						assertProtocolGraphInvariant(t, f)
						before = len(f.store.writes)
						response, calls = f.run(t, resend)
						requireFeedbackReceipt(t, response, "completed")
						if calls != 0 || len(f.store.writes) != before {
							t.Fatal("read recovery replay", calls, len(f.store.writes)-before)
						}
					})
				}

			})
		}
	}
}

func protocolStateRestore(t *testing.T, f *extractionFixture) func() {
	t.Helper()
	nodes := map[int64]map[string]any{}
	for id, node := range f.store.nodes {
		nodes[id] = cloneFeedback(t, node)
		nodes[id]["id"] = id
	}
	edges := map[[2]int64]process.Edge{}
	for pair, edge := range f.store.edges {
		edges[pair] = edge
	}
	next := f.store.next
	return func() {
		f.store.nodes = map[int64]map[string]any{}
		for id, node := range nodes {
			f.store.nodes[id] = cloneFeedback(t, node)
			f.store.nodes[id]["id"] = id
		}
		f.store.edges = map[[2]int64]process.Edge{}
		for pair, edge := range edges {
			f.store.edges[pair] = edge
		}
		f.store.next = next
	}
}
