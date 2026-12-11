package acpharness

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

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
	client.finishTurn(nil)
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

// slowTextSink makes every delta cost a blocking call, as kagent's UpdateTask
// does, and counts them.
type slowTextSink struct {
	recordingSink
	deltas int
}

func (s *slowTextSink) TextDelta(delta harnessruntime.TextDelta) error {
	s.deltas++
	time.Sleep(2 * time.Millisecond)
	return s.recordingSink.TextDelta(delta)
}

// A chatty agent must not outrun the handler: thousands of chunks arrive as a
// handful of deltas, in order, and tool events keep their place after the text.
func TestTextChunksAreBatched(t *testing.T) {
	t.Parallel()
	sink := &slowTextSink{}
	client := newACPClient(testBackend{})
	client.setSink(sink)
	ctx := context.Background()

	var want strings.Builder
	start := time.Now()
	for i := 0; i < 5000; i++ {
		chunk := fmt.Sprintf("%d ", i)
		want.WriteString(chunk)
		if err := client.SessionUpdate(ctx, acp.SessionNotification{Update: acp.UpdateAgentMessageText(chunk)}); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("handler took %s for 5000 chunks; it is blocking on the sink", elapsed)
	}
	if err := client.SessionUpdate(ctx, toolCall("c1", "terminal", nil)); err != nil {
		t.Fatal(err)
	}
	if sink.text != want.String() {
		t.Fatalf("text before the tool call is incomplete or out of order (%d of %d bytes)", len(sink.text), want.Len())
	}
	if sink.deltas > 50 {
		t.Fatalf("%d deltas for 5000 chunks, want batches", sink.deltas)
	}
	client.finishTurn(nil)
}

// Text left in the buffer is sent by the timer, without waiting for a tool
// event or the end of the turn.
func TestBufferedTextIsFlushedByTimer(t *testing.T) {
	t.Parallel()
	sink := &lockedSink{}
	client := newACPClient(testBackend{})
	client.setSink(sink)
	if err := client.SessionUpdate(context.Background(), acp.SessionNotification{Update: acp.UpdateAgentMessageText("hi")}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for sink.get() != "hi" {
		if time.Now().After(deadline) {
			t.Fatalf("text not flushed, got %q", sink.get())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type lockedSink struct {
	recordingSink
	mu sync.Mutex
}

func (s *lockedSink) TextDelta(delta harnessruntime.TextDelta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recordingSink.TextDelta(delta)
}

func (s *lockedSink) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text
}
