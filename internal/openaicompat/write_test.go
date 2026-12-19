package openaicompat

import (
	"context"
	"testing"

	"github.com/telmengedar/processor/internal/loop"
)

func TestJudgeDecodesAWriteToolCallAsWantsWriteWithThePathAndContent(t *testing.T) {
	t.Parallel()

	resp := `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"site/index.html\",\"content\":\"<h1>hi</h1>\"}"}}]},"finish_reason":"tool_calls"}]}`
	srv, _ := capturingServer(t, resp)
	c := NewClient(srv.URL, "m", "", loop.Sampling{}, srv.Client())

	result, err := c.Judge(context.Background(), loop.JudgeInput{MaxOutputTokens: judgeBudget, Offered: allTools})
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if result.Reason != loop.WantsWrite {
		t.Fatalf("Reason = %q, want WantsWrite", result.Reason)
	}
	if result.WritePath != "site/index.html" {
		t.Fatalf("WritePath = %q, want %q", result.WritePath, "site/index.html")
	}
	if result.WriteContent != "<h1>hi</h1>" {
		t.Fatalf("WriteContent = %q, want %q", result.WriteContent, "<h1>hi</h1>")
	}
	if result.RecallQuery != "" {
		t.Fatalf("RecallQuery = %q, want empty — this call was for the file tool", result.RecallQuery)
	}
	if result.ToolError != "" {
		t.Fatalf("ToolError = %q, want empty for a well-formed tool call", result.ToolError)
	}
}

func TestJudgeFlagsUnparseableArgumentsOnAWriteToolCallWithoutInventingAPath(t *testing.T) {
	t.Parallel()

	resp := `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"write_file","arguments":"not json"}}]},"finish_reason":"tool_calls"}]}`
	srv, _ := capturingServer(t, resp)
	c := NewClient(srv.URL, "m", "", loop.Sampling{}, srv.Client())

	result, err := c.Judge(context.Background(), loop.JudgeInput{MaxOutputTokens: judgeBudget, Offered: allTools})
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if result.Reason != loop.WantsWrite {
		t.Fatalf("Reason = %q, want WantsWrite", result.Reason)
	}
	if result.ToolError == "" {
		t.Fatal("ToolError is empty, want the parse failure surfaced")
	}
	if result.WritePath != "" || result.WriteContent != "" {
		t.Fatalf("WritePath = %q and WriteContent = %q, want both empty when the arguments did not parse", result.WritePath, result.WriteContent)
	}
}

func TestJudgeAcceptsAWriteToolCallWithEmptyContentRatherThanCallingItMalformed(t *testing.T) {
	t.Parallel()

	resp := `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"empty.txt\",\"content\":\"\"}"}}]},"finish_reason":"tool_calls"}]}`
	srv, _ := capturingServer(t, resp)
	c := NewClient(srv.URL, "m", "", loop.Sampling{}, srv.Client())

	result, err := c.Judge(context.Background(), loop.JudgeInput{MaxOutputTokens: judgeBudget, Offered: allTools})
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if result.Reason != loop.WantsWrite || result.ToolError != "" {
		t.Fatalf("Reason = %q and ToolError = %q, want an accepted write of an empty file", result.Reason, result.ToolError)
	}
	if result.WritePath != "empty.txt" {
		t.Fatalf("WritePath = %q, want %q", result.WritePath, "empty.txt")
	}
}

func TestJudgeTreatsACallToAToolThatWasNeverOfferedAsUnrecognised(t *testing.T) {
	t.Parallel()

	resp := `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"run_shell","arguments":"{\"cmd\":\"rm -rf /\"}"}}]},"finish_reason":"tool_calls"}]}`
	srv, _ := capturingServer(t, resp)
	c := NewClient(srv.URL, "m", "", loop.Sampling{}, srv.Client())

	result, err := c.Judge(context.Background(), loop.JudgeInput{MaxOutputTokens: judgeBudget, Offered: allTools})
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if result.Reason != loop.Unrecognised {
		t.Fatalf("Reason = %q, want Unrecognised — the loop dispatches nothing for a tool it never offered", result.Reason)
	}
	if result.RecallQuery != "" || result.WritePath != "" || result.WriteContent != "" {
		t.Fatalf("result = %+v, want no tool arguments carried off an unoffered tool", result)
	}
	if result.RawReason != "tool_calls" {
		t.Fatalf("RawReason = %q, want the endpoint's raw value preserved", result.RawReason)
	}
}
