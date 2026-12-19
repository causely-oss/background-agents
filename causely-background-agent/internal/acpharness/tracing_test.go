package acpharness

import (
	"context"
	"testing"
	"time"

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
	if got.ServerAddress != "api.openai.com" || got.ServerPort != 443 {
		t.Fatalf("endpoint = %q:%d", got.ServerAddress, got.ServerPort)
	}
	custom := runtimeTelemetry(Model{Provider: "openai", Name: "gpt-5", BaseURL: "https://llm.internal:8443/v1"}, nil)
	if err := custom.Validate(); err != nil || custom.ServerAddress != "llm.internal" || custom.ServerPort != 8443 {
		t.Fatalf("custom endpoint = %+v, %v", custom, err)
	}
}

func intp(v int) *int { return &v }

// The endpoint is the ModelConfig's base URL, else the provider's public host.
func TestModelEndpoint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		model Model
		host  string
		port  int
	}{
		{"openai default", Model{Provider: "openai"}, "api.openai.com", 443},
		{"anthropic default", Model{Provider: "anthropic"}, "api.anthropic.com", 443},
		{"https base url", Model{Provider: "openai", BaseURL: "https://api.openai.com/v1"}, "api.openai.com", 443},
		{"explicit port", Model{Provider: "openai", BaseURL: "https://llm.internal:8443/v1"}, "llm.internal", 8443},
		{"plain http", Model{Provider: "openai", BaseURL: "http://litellm.svc/v1"}, "litellm.svc", 80},
		{"no scheme default", Model{Provider: "anthropic", BaseURL: "https://proxy.example.com"}, "proxy.example.com", 443},
		{"unparsable", Model{Provider: "openai", BaseURL: "http://[::1"}, "", 0},
		{"no host", Model{Provider: "openai", BaseURL: "/v1"}, "", 0},
		{"unknown provider", Model{Provider: "mistral"}, "", 0},
	} {
		host, port := tc.model.endpoint()
		if host != tc.host || port != tc.port {
			t.Errorf("%s: endpoint = %q:%d, want %q:%d", tc.name, host, port, tc.host, tc.port)
		}
	}
}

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

// A turn is reported as one model request per agent step: the request that
// produced a batch of (parallel) tool calls, then the request after the last
// result, then the final answer. Steps carry no tokens; the turn's usage is
// reported separately.
func TestStepTrackerReportsModelRequests(t *testing.T) {
	t.Parallel()
	sink := &recordingSink{}
	client := newACPClient(testBackend{})
	client.steps.model = Model{Provider: "openai", Name: "gpt-5-mini", BaseURL: "https://llm.internal:8443/v1"}
	client.setSink(sink)
	ctx := context.Background()
	update := func(n acp.SessionNotification) {
		t.Helper()
		if err := client.SessionUpdate(ctx, n); err != nil {
			t.Fatal(err)
		}
	}

	update(toolCall("a", "terminal", nil)) // request 1 ends with two parallel calls
	update(toolCall("b", "terminal", nil))
	if len(sink.models) != 1 || sink.models[0].StopReason != "tool_call" {
		t.Fatalf("after the first calls: %+v", sink.models)
	}
	if got := sink.models[0]; got.ServerAddress != "llm.internal" || got.ServerPort != 8443 {
		t.Fatalf("model call endpoint = %q:%d", got.ServerAddress, got.ServerPort)
	}
	update(toolDone("a", acp.ToolCallStatusCompleted, "ok"))
	if len(sink.models) != 1 {
		t.Fatalf("a request must not start before the last result: %+v", sink.models)
	}
	update(toolDone("b", acp.ToolCallStatusCompleted, "ok"))
	update(toolCall("c", "terminal", nil)) // request 2
	update(toolDone("c", acp.ToolCallStatusCompleted, "ok"))
	client.finishTurn(nil) // request 3: the answer

	var reasons []string
	for _, m := range sink.models {
		reasons = append(reasons, m.StopReason)
		if m.UsageOnly || m.Provider != "openai" || m.RequestModel != "gpt-5-mini" || m.Start.IsZero() || m.End.Before(m.Start) {
			t.Fatalf("model call = %+v", m)
		}
		if m.InputTokens != 0 || m.OutputTokens != 0 {
			t.Fatalf("steps must not carry tokens: %+v", m)
		}
	}
	want := []string{"tool_call", "tool_call", "stop"}
	if len(reasons) != len(want) || reasons[0] != want[0] || reasons[1] != want[1] || reasons[2] != want[2] {
		t.Fatalf("finish reasons = %v, want %v", reasons, want)
	}
}

func TestStepTrackerMarksFailedTurn(t *testing.T) {
	t.Parallel()
	sink := &recordingSink{}
	client := newACPClient(testBackend{})
	client.setSink(sink)
	client.finishTurn(context.DeadlineExceeded)
	if len(sink.models) != 1 || sink.models[0].StopReason != "error" || sink.models[0].ErrorType == "" {
		t.Fatalf("failed turn = %+v", sink.models)
	}
	// A result for a call the tracker never saw must not start a request.
	client.steps.toolResult(time.Now(), "unknown")
	client.finishTurn(nil)
	if len(sink.models) != 1 {
		t.Fatalf("unexpected extra request: %+v", sink.models)
	}
}
