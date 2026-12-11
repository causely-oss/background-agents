package acpharness

import (
	"context"
	"net/url"
	"strconv"
	"time"

	acp "github.com/coder/acp-go-sdk"
	harnessruntime "github.com/kagent-dev/kagent/go/harness/runtime"
	"github.com/kagent-dev/kagent/go/pkg/telemetry"
	"github.com/kagent-dev/kagent/go/pkg/tracing"
	"go.opentelemetry.io/otel/attribute"
)

// Tracing is kagent's. Its harness runtime (harness/runtime/a2a) opens a span
// per A2A turn and writes the GenAI execute_tool spans, token metrics and
// tool metrics from the events this harness reports while translating the
// ACP stream: tool calls and results (client.go) and the turn's token usage
// (reportTurnUsage). ACP has no per-model-call events, so the model requests
// are reconstructed as chat spans from the tool-call boundaries (stepTracker)
// and the usage is reported once per turn, which kagent records in its token
// metrics and this harness also puts on the turn span.
//
// For a BYO Harness the controller passes the exporter settings as standard
// OTEL_* variables, which telemetry.Init reads.

// initTelemetry installs kagent's OpenTelemetry providers. Metrics are
// deferred until the first request, as kagent's own harnesses do, because
// every Actor restored from one Substrate snapshot would otherwise share one
// metric identity.
func initTelemetry(ctx context.Context, serviceName string) (*telemetry.Providers, error) {
	return telemetry.Init(ctx, telemetry.Options{
		Defaults:     tracing.RuntimeTelemetry{}.ResourceDefaults(serviceName),
		DeferMetrics: true,
	})
}

// runtimeTelemetry is the telemetry contract for kagent's runtime: the
// compiled model, for attributing usage, and the standard GenAI content
// capture switch (OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT).
// kagent's runtime identity only names its own runtimes, so it is left empty.
func runtimeTelemetry(model Model, environ []string) tracing.RuntimeTelemetry {
	address, port := model.endpoint()
	return tracing.RuntimeTelemetry{
		Provider: model.Provider, Model: model.Name, ServerAddress: address, ServerPort: port,
	}.WithEnvironment(environ)
}

// publicEndpoints are the hosts a provider's SDK calls when the ModelConfig sets
// no base URL.
var publicEndpoints = map[string]string{"openai": "api.openai.com", "anthropic": "api.anthropic.com"}

// endpoint is the host and port of the model endpoint for server.address and
// server.port: the ModelConfig's base URL, else the provider's public endpoint.
// It is the configured endpoint, as for kagent's own harnesses, not one observed
// per request. An unparsable URL or an unknown provider gives ("", 0), which
// leaves the attributes off.
func (m Model) endpoint() (string, int) {
	if m.BaseURL == "" {
		if host, ok := publicEndpoints[m.Provider]; ok {
			return host, 443
		}
		return "", 0
	}
	u, err := url.Parse(m.BaseURL)
	if err != nil || u.Hostname() == "" {
		return "", 0
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err == nil {
			return u.Hostname(), n
		}
		return "", 0
	}
	if u.Scheme == "http" {
		return u.Hostname(), 80
	}
	return u.Hostname(), 443
}

// reportTurnUsage records one turn's token usage: as a usage-only model call
// for kagent's token metrics, and as GenAI usage attributes on the turn span.
func reportTurnUsage(ctx context.Context, sink harnessruntime.ModelCallSink, model Model, usage *turnUsage) {
	if usage == nil {
		return
	}
	input := usage.Input
	cacheRead := 0
	if usage.CacheRead != nil {
		cacheRead = *usage.CacheRead
		input += cacheRead
	}
	address, port := model.endpoint()
	sink.ModelCall(harnessruntime.ModelCall{
		Provider: model.Provider, RequestModel: model.Name, ServerAddress: address, ServerPort: port,
		InputTokens: int64(input), CacheReadTokens: int64(cacheRead), OutputTokens: int64(usage.Output),
		UsageOnly: true,
	})
	attributes := []attribute.KeyValue{
		attribute.Int("gen_ai.usage.input_tokens", input),
		attribute.Int("gen_ai.usage.output_tokens", usage.Output),
	}
	if usage.CacheRead != nil {
		attributes = append(attributes, attribute.Int("gen_ai.usage.cache_read.input_tokens", cacheRead))
	}
	tracing.InvocationFromContext(ctx).SetAttributes(attributes...)
}

// turnUsage is the token usage of one turn as the agent counts it: Input is
// uncached input tokens, CacheRead the cache hits (ACP usage has no
// cache-write count).
type turnUsage struct {
	Input, Output int
	CacheRead     *int
}

// usageMeter turns the session-cumulative usage the agent returns with each
// ACP prompt response (Hermes' agent.session_* counters; OpenCode's session
// total) into per-turn usage. The baseline resets whenever the runner
// reconnects, and counters that go backwards are taken as a new baseline,
// so an agent that restarts its counters per process is handled too. A turn
// that fails without a prompt response (for example the time limit) reports
// nothing, and its tokens are counted in the next turn.
type usageMeter struct {
	last *acp.Usage
}

func (m *usageMeter) reset() { m.last = nil }

func (m *usageMeter) turn(total *acp.Usage) *turnUsage {
	if total == nil {
		return nil
	}
	previous := m.last
	current := *total
	m.last = &current
	if previous == nil || current.InputTokens < previous.InputTokens || current.OutputTokens < previous.OutputTokens {
		previous = &acp.Usage{}
	}
	u := &turnUsage{
		Input:  current.InputTokens - previous.InputTokens,
		Output: current.OutputTokens - previous.OutputTokens,
	}
	if current.CachedReadTokens != nil {
		read := *current.CachedReadTokens
		if previous.CachedReadTokens != nil && *previous.CachedReadTokens <= read {
			read -= *previous.CachedReadTokens
		}
		u.CacheRead = &read
	}
	return u
}

// stepTracker reports the turn's model requests as GenAI chat spans.
//
// ACP reports no model requests, only the tool calls the agent makes between
// them, so the requests are reconstructed from those: an agent loop is one
// model request, then its tool calls (in parallel when it asks for several),
// then the next request once the last result is in. A step therefore runs from
// the turn start, or from the last tool result, to the first tool call that
// follows (finish reason "tool_call"), and the last step runs to the end of the
// turn (finish reason "stop"). The times are the agent's own work as the
// client observes it, including its time between requests, not the provider's
// latency.
//
// The steps carry no token counts. ACP reports usage only as a session total
// with the prompt response, so reportTurnUsage records it once per turn,
// separately, and the tokens are not counted twice.
type stepTracker struct {
	model Model
	// open is true while a model request is in flight: from the turn start or
	// the last tool result to the first tool call that follows.
	open    bool
	start   time.Time
	pending map[string]bool
}

func (s *stepTracker) begin(now time.Time) {
	s.open, s.start, s.pending = true, now, map[string]bool{}
}

func (s *stepTracker) emit(sink harnessruntime.ModelCallSink, end time.Time, reason, errorType string) {
	address, port := s.model.endpoint()
	sink.ModelCall(harnessruntime.ModelCall{
		Provider: s.model.Provider, RequestModel: s.model.Name, ServerAddress: address, ServerPort: port,
		StopReason: reason, ErrorType: errorType,
		Start: s.start, End: end,
	})
	s.open = false
}

func (s *stepTracker) toolCall(sink harnessruntime.ModelCallSink, now time.Time, id string) {
	if s.pending == nil {
		return
	}
	if s.open {
		s.emit(sink, now, "tool_call", "")
	}
	s.pending[id] = true
}

func (s *stepTracker) toolResult(now time.Time, id string) {
	if !s.pending[id] {
		return
	}
	delete(s.pending, id)
	if len(s.pending) == 0 {
		s.open, s.start = true, now
	}
}

func (s *stepTracker) finish(sink harnessruntime.ModelCallSink, now time.Time, err error) {
	if !s.open {
		return
	}
	reason, errorType := "stop", ""
	if err != nil {
		reason, errorType = "error", "error"
	}
	s.emit(sink, now, reason, errorType)
}
