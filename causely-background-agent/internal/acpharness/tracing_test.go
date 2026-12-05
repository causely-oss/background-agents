package acpharness

import (
	"context"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	harnessruntime "github.com/kagent-dev/kagent/go/harness/runtime"
)

func toolCall(id, title string, rawInput any) acp.SessionNotification {
	return acp.SessionNotification{Update: acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{
		ToolCallId: acp.ToolCallId(id), Title: title, Kind: acp.ToolKindExecute, RawInput: rawInput,
		SessionUpdate: "tool_call",
	}}}
}

func toolDone(id string, status acp.ToolCallStatus, rawOutput any) acp.SessionNotification {
	return acp.SessionNotification{Update: acp.SessionUpdate{ToolCallUpdate: &acp.SessionToolCallUpdate{
		ToolCallId: acp.ToolCallId(id), Status: &status, RawOutput: rawOutput, SessionUpdate: "tool_call_update",
	}}}
}

// The ACP client reports the backend's tool names, the MCP server and tool,
// and the arguments, and pairs results with their call.
func TestToolEventsForKagentRuntime(t *testing.T) {
	sink := &recordingSink{}
	client := newACPClient(testBackend{})
	client.setSink(sink)
	ctx := context.Background()

	if err := client.SessionUpdate(ctx, toolCall("c1", "causely.get_issue_details", map[string]any{"issue_id": "abc"})); err != nil {
		t.Fatal(err)
	}
	if c := sink.call; c.Name != "causely.get_issue_details" || c.MCPServer != "causely" || c.MCPTool != "get_issue_details" || c.Arguments["issue_id"] != "abc" {
		t.Fatalf("mcp call = %+v", c)
	}

	if err := client.SessionUpdate(ctx, toolCall("c2", "terminal", nil)); err != nil {
		t.Fatal(err)
	}
	if c := sink.call; c.Name != "terminal" || c.MCPServer != "" {
		t.Fatalf("terminal call = %+v", c)
	}
	if err := client.SessionUpdate(ctx, toolDone("c2", acp.ToolCallStatusFailed, "denied")); err != nil {
		t.Fatal(err)
	}
	if r := sink.result; r.ID != "c2" || r.Name != "terminal" || !r.IsError {
		t.Fatalf("result = %+v", r)
	}
}

type modelCalls []harnessruntime.ModelCall

func (m *modelCalls) ModelCall(call harnessruntime.ModelCall) { *m = append(*m, call) }

func TestReportTurnUsage(t *testing.T) {
	var calls modelCalls
	model := Model{Name: "claude-opus-5-5", Provider: "anthropic"}
	read := 900
	reportTurnUsage(context.Background(), &calls, model, &turnUsage{Input: 100, Output: 20, CacheRead: &read})
	reportTurnUsage(context.Background(), &calls, model, nil)
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	c := calls[0]
	// kagent's ModelCall counts cached tokens in InputTokens.
	if !c.UsageOnly || c.InputTokens != 1000 || c.CacheReadTokens != 900 || c.OutputTokens != 20 ||
		c.Provider != "anthropic" || c.RequestModel != "claude-opus-5-5" {
		t.Fatalf("call = %+v", c)
	}
}

func TestRuntimeTelemetry(t *testing.T) {
	model := Model{Name: "gpt-5", Provider: "openai"}
	got := runtimeTelemetry(model, []string{"OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=true"})
	if !got.CaptureContent || got.Model != "gpt-5" || got.Provider != "openai" || got.Runtime != "" {
		t.Fatalf("telemetry = %+v", got)
	}
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
	if runtimeTelemetry(model, nil).CaptureContent {
		t.Fatal("capture must be off by default")
	}
}

func intp(v int) *int { return &v }

func TestUsageMeterTurnsSessionTotalsIntoTurnUsage(t *testing.T) {
	var m usageMeter
	if m.turn(nil) != nil {
		t.Fatal("no report should give no usage")
	}
	u := m.turn(&acp.Usage{InputTokens: 100, OutputTokens: 10, CachedReadTokens: intp(50)})
	if u.Input != 100 || u.Output != 10 || *u.CacheRead != 50 {
		t.Fatalf("first turn = %+v", u)
	}
	u = m.turn(&acp.Usage{InputTokens: 250, OutputTokens: 30, CachedReadTokens: intp(170)})
	if u.Input != 150 || u.Output != 20 || *u.CacheRead != 120 {
		t.Fatalf("second turn = %+v", u)
	}
	// A restarted agent starts its counters again.
	m.reset()
	u = m.turn(&acp.Usage{InputTokens: 40, OutputTokens: 4})
	if u.Input != 40 || u.Output != 4 || u.CacheRead != nil {
		t.Fatalf("after reset = %+v", u)
	}
	// Counters that went backwards without a reset are taken as a new baseline.
	u = m.turn(&acp.Usage{InputTokens: 5, OutputTokens: 1})
	if u.Input != 5 || u.Output != 1 {
		t.Fatalf("after drop = %+v", u)
	}
}
