package acpharness

import (
	"context"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	harnessruntime "github.com/kagent-dev/kagent/go/harness/runtime"
)

type recordingSink struct {
	text   string
	call   harnessruntime.ToolCall
	result harnessruntime.ToolResult
	models []harnessruntime.ModelCall
}

func (*recordingSink) SessionStarted(harnessruntime.SessionStarted) error { return nil }
func (s *recordingSink) TextDelta(delta harnessruntime.TextDelta) error {
	s.text += delta.Text
	return nil
}
func (s *recordingSink) ToolCall(call harnessruntime.ToolCall) error { s.call = call; return nil }
func (s *recordingSink) ModelCall(call harnessruntime.ModelCall)     { s.models = append(s.models, call) }
func (s *recordingSink) ToolResult(result harnessruntime.ToolResult) error {
	s.result = result
	return nil
}

func TestACPClientForwardsText(t *testing.T) {
	t.Parallel()
	sink := &recordingSink{}
	client := newACPClient(testBackend{})
	client.setSink(sink)
	err := client.SessionUpdate(context.Background(), acp.SessionNotification{Update: acp.UpdateAgentMessageText("hello")})
	if err != nil {
		t.Fatal(err)
	}
	if sink.text != "hello" {
		t.Fatalf("got %q, want hello", sink.text)
	}
}

func TestACPClientRejectsPermission(t *testing.T) {
	t.Parallel()
	client := newACPClient(testBackend{})
	response, err := client.RequestPermission(context.Background(), acp.RequestPermissionRequest{Options: []acp.PermissionOption{{
		OptionId: "deny", Kind: acp.PermissionOptionKindRejectOnce, Name: "Reject",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if response.Outcome.Selected == nil || response.Outcome.Selected.OptionId != "deny" {
		t.Fatalf("unexpected response: %#v", response)
	}
}

// testBackend names tool calls by their title and treats "server.tool" as
// an MCP tool, enough to test the shared client.
type testBackend struct{}

func (testBackend) Name() string                     { return "Test" }
func (testBackend) Command() []string                { return []string{"true"} }
func (testBackend) Environment(Layout) []string      { return nil }
func (testBackend) SecretEnvName(name string) string { return name }
func (testBackend) Prepare(Input) (Model, error)     { return Model{}, nil }
func (testBackend) ToolCall(title, _ string, rawInput any) (string, map[string]any) {
	arguments, _ := rawInput.(map[string]any)
	return title, arguments
}
func (testBackend) MCPTool(name string) (string, string) {
	server, tool, ok := strings.Cut(name, ".")
	if !ok {
		return "", ""
	}
	return server, tool
}
