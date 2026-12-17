package process_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

func feedbackTestBody(t *testing.T, title string, fields map[string]any) string {
	t.Helper()
	keys := []string{}
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := []string{title, "", "Fields"}
	for _, key := range keys {
		lines = append(lines, key+": "+extractionText(t, fields[key]))
	}
	return strings.Join(lines, "\n")
}

func feedbackRemovalSnapshot(t *testing.T) map[string]any {
	t.Helper()
	snapshot := cloneFeedback(t, feedbackCalls(t)[0].Snapshot)
	snapshot["snapshotAt"] = "2026-12-19T09:00:00Z"
	snapshot["feedback"].(map[string]any)["comment"] = "synthetic no rule"
	return snapshot
}

func feedbackActualSupport(f *extractionFixture, key string) int {
	id := f.node(key)["id"].(int64)
	count := 0
	for _, edge := range f.store.edges {
		if edge.Source == id && edge.Context == "derived-from" && edge.LinkType == "Unidirectional" {
			count++
		}
	}
	return count
}

func feedbackCommittedEvidence(t *testing.T, f *feedbackHTTP, key string) []any {
	t.Helper()
	evidence := []string{}
	for _, node := range f.nodes {
		if node["type"] != "feedback" || node["content"] == "" {
			continue
		}
		fields := feedbackFields(t, node)
		for _, ref := range strings.Fields(fmt.Sprint(fields["derivations"])) {
			parts := strings.Split(ref, ".")
			if len(parts) != 3 || parts[0] == "t" {
				continue
			}
			level := map[string]string{"j": "Job", "k": "Campaign", "c": "Customer"}[parts[0]]
			polarity := map[string]string{"d": "demand", "p": "preference", "a": "acceptance"}[parts[1]]
			resolved := fmt.Sprintf("Fact %s %.0f | %s | topic %s", level, fields[strings.ToLower(level)+"Id"], polarity, parts[2])
			if resolved == key {
				evidence = append(evidence, node["name"].(string)+"@"+fields["evidenceAt"].(string))
				break
			}
		}
	}
	sort.Strings(evidence)
	result := []any{}
	for _, entry := range evidence {
		result = append(result, entry)
	}
	return result
}
