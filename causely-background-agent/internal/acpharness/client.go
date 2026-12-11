package acpharness

import (
	"context"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	harnessruntime "github.com/kagent-dev/kagent/go/harness/runtime"
)

// acpClient is the client side of the ACP connection: it streams the
// agent's text and tool events to kagent's runtime and rejects every
// permission request, because nobody is there to approve one.
type acpClient struct {
	backend   Backend
	mu        sync.RWMutex
	sink      harnessruntime.EventSink
	toolNames map[string]string
	steps     stepTracker

	// text is the assistant text received since the last flush. See
	// SessionUpdate for why text is buffered.
	text     strings.Builder
	flushing *time.Timer
	flushErr error
}

const (
	// textFlushInterval and textFlushSize bound how long, and how much, text
	// is held back before it is sent to kagent.
	textFlushInterval = 250 * time.Millisecond
	textFlushSize     = 16 << 10
)

func newACPClient(backend Backend) *acpClient {
	return &acpClient{backend: backend, toolNames: map[string]string{}}
}

func (c *acpClient) setSink(sink harnessruntime.EventSink) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sink = sink
	if sink != nil {
		c.steps.begin(time.Now())
		return
	}
	c.stopFlushTimer()
	c.text.Reset()
	c.flushErr = nil
}

func (c *acpClient) stopFlushTimer() {
	if c.flushing != nil {
		c.flushing.Stop()
		c.flushing = nil
	}
}

// flushText sends the buffered assistant text to kagent as one delta. The
// caller holds c.mu.
func (c *acpClient) flushText() error {
	c.stopFlushTimer()
	if c.text.Len() == 0 || c.sink == nil {
		return nil
	}
	text := c.text.String()
	c.text.Reset()
	return c.sink.TextDelta(harnessruntime.TextDelta{Text: text})
}

// flushTextOnTimer is flushText for the timer; there is no caller to return
// an error to, so it is returned by the next SessionUpdate.
func (c *acpClient) flushTextOnTimer() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.flushText(); err != nil && c.flushErr == nil {
		c.flushErr = err
	}
}

// finishTurn closes the turn's last model step. err is the prompt's result: a
// failed turn marks that step as failed. Call it while the sink is still set.
func (c *acpClient) finishTurn(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sink != nil {
		_ = c.flushText()
		c.steps.finish(c.sink, time.Now(), err)
	}
}

func (c *acpClient) SessionUpdate(_ context.Context, notification acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sink == nil {
		return nil
	}
	if err := c.flushErr; err != nil {
		c.flushErr = nil
		return err
	}
	update := notification.Update
	switch {
	case update.AgentMessageChunk != nil && update.AgentMessageChunk.Content.Text != nil:
		// An agent streams its answer a few tokens at a time, and the ACP
		// SDK delivers notifications to this handler through a fixed queue
		// (1024) and closes the connection when it overflows. Sending each
		// chunk to kagent is a blocking RPC (an UpdateTask through the egress
		// gateway), so a chatty agent on a cold Actor fell behind and its
		// turn failed with "peer disconnected". Buffer the text and send it
		// in batches, so the handler stays fast. Tool events flush it first,
		// which keeps the order.
		c.text.WriteString(update.AgentMessageChunk.Content.Text.Text)
		if c.text.Len() >= textFlushSize {
			return c.flushText()
		}
		if c.flushing == nil {
			c.flushing = time.AfterFunc(textFlushInterval, c.flushTextOnTimer)
		}
		return nil
	case update.ToolCall != nil:
		if err := c.flushText(); err != nil {
			return err
		}
		// kagent names the execute_tool span after Name, so the backend
		// reduces the ACP title to a bare tool name; anything else it knows
		// about the call is an argument, which kagent records only under
		// content capture.
		id := string(update.ToolCall.ToolCallId)
		name, arguments := c.backend.ToolCall(update.ToolCall.Title, string(update.ToolCall.Kind), update.ToolCall.RawInput)
		c.toolNames[id] = name
		c.steps.toolCall(c.sink, time.Now(), id)
		server, tool := c.backend.MCPTool(name)
		return c.sink.ToolCall(harnessruntime.ToolCall{ID: id, Name: name, Arguments: arguments, MCPServer: server, MCPTool: tool})
	case update.ToolCallUpdate != nil && update.ToolCallUpdate.Status != nil:
		status := *update.ToolCallUpdate.Status
		if status != acp.ToolCallStatusCompleted && status != acp.ToolCallStatusFailed {
			return nil
		}
		if err := c.flushText(); err != nil {
			return err
		}
		id := string(update.ToolCallUpdate.ToolCallId)
		c.steps.toolResult(time.Now(), id)
		return c.sink.ToolResult(harnessruntime.ToolResult{
			ID: id, Name: c.toolNames[id], Result: update.ToolCallUpdate.RawOutput,
			IsError: status == acp.ToolCallStatusFailed,
		})
	default:
		return nil
	}
}

func (c *acpClient) RequestPermission(_ context.Context, request acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	for _, option := range request.Options {
		if option.Kind == acp.PermissionOptionKindRejectOnce || option.Kind == acp.PermissionOptionKindRejectAlways {
			return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
				Selected: &acp.RequestPermissionOutcomeSelected{Outcome: "selected", OptionId: option.OptionId},
			}}, nil
		}
	}
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
		Cancelled: &acp.RequestPermissionOutcomeCancelled{Outcome: "cancelled"},
	}}, nil
}

func (c *acpClient) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, acp.NewMethodNotFound("fs/read_text_file")
}

func (c *acpClient) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, acp.NewMethodNotFound("fs/write_text_file")
}

func (c *acpClient) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound("terminal/create")
}

func (c *acpClient) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, acp.NewMethodNotFound("terminal/kill")
}

func (c *acpClient) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, acp.NewMethodNotFound("terminal/output")
}

func (c *acpClient) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound("terminal/release")
}

func (c *acpClient) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound("terminal/wait_for_exit")
}

var _ acp.Client = (*acpClient)(nil)
