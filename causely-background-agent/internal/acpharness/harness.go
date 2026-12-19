// Package acpharness is a kagent BYO Harness runtime for agents that speak
// the Agent Client Protocol (ACP) over stdio: it serves A2A on the Actor's
// private port and drives the agent's ACP process. A Backend (Hermes,
// OpenCode) supplies the agent-specific parts: its command, how kagent's
// configuration becomes the agent's configuration, and how its tool calls
// are named. Everything else (bootstrap, deployment policy, credentials,
// turn limits, telemetry, A2A) is shared.
package acpharness

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"

	a2atype "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/kagent-dev/kagent/go/adk/pkg/app"
	"github.com/kagent-dev/kagent/go/adk/pkg/bootstrap"
	runtimeconfig "github.com/kagent-dev/kagent/go/adk/pkg/config"
	contract "github.com/kagent-dev/kagent/go/api/bootstrap"
	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
	runtimea2a "github.com/kagent-dev/kagent/go/harness/runtime/a2a"
	"github.com/kagent-dev/kagent/go/harness/runtime/continuation"
	"github.com/kagent-dev/kagent/go/pkg/logging"
)

const (
	// ConfigEnv and AgentCardEnv carry the configuration directly, for
	// running the image outside kagent (--check, local tests). In an Actor
	// kagent provides KAGENT_BOOTSTRAP_JSON instead and the harness fetches
	// the configuration from the control plane.
	ConfigEnv    = "KAGENT_CONFIG_JSON"
	AgentCardEnv = "KAGENT_AGENT_CARD_JSON"
	// DataDir is the agent's HOME and state, under Substrate's snapshot.
	DataDir = "/data"
	// WorkspaceDir is the agent's working directory. Not /data/workspace:
	// Substrate mounts /data as a fresh tmpfs with a root-owned
	// /data/workspace the harness's user cannot write to.
	WorkspaceDir = "/data/work"
	// SkillsDir holds the skills baked into the image.
	SkillsDir = "/opt/causely/skills"
	// secretsDir holds credential files (the gh token). It is
	// deliberately outside /data, which Substrate snapshots, and must match
	// the path in gh-wrapper.sh.
	secretsDir  = "/tmp/causely-secrets"
	privatePort = "80"
)

// Backend is one ACP agent.
type Backend interface {
	// Name is the agent's name in logs and errors, e.g. "Hermes".
	Name() string
	// Command starts the agent's ACP server on stdio.
	Command() []string
	// Environment is added to the agent process's environment, after the
	// shared one (for example HERMES_HOME).
	Environment(l Layout) []string
	// SecretEnvName is the name under which a kagent MCP header credential
	// variable is passed to the agent process. Return name unchanged to
	// keep it.
	SecretEnvName(name string) string
	// Prepare writes the agent's configuration from kagent's and returns the
	// model it uses, for attributing token usage.
	Prepare(in Input) (Model, error)
	// ToolCall names an ACP tool call for kagent's execute_tool span, and
	// returns its arguments (rawInput when the agent sends it).
	ToolCall(title string, kind string, rawInput any) (name string, arguments map[string]any)
	// MCPTool splits a tool name into MCP server and tool, or returns "", ""
	// for a tool that is not an MCP tool.
	MCPTool(name string) (server, tool string)
}

// Input is what a Backend's Prepare receives.
type Input struct {
	Agent  *configv1.ADKAgentConfig
	Policy policy.Policy
	Env    RuntimeEnv
	Layout Layout
}

// Model identifies the model a backend was configured with.
type Model struct {
	Provider string // GenAI provider name, e.g. "anthropic", "openai"
	Name     string
	// BaseURL is the ModelConfig's base URL, or "" for the provider's public
	// endpoint. It only names the endpoint on telemetry; the backend reads its
	// own copy.
	BaseURL string
}

// Layout says where on disk the agent keeps its state.
type Layout struct {
	DataDir   string // HOME
	Workspace string // the agent's working directory and ACP session cwd
	SkillsDir string // read-only skills baked into the image, or ""
}

// Main runs the harness for b and exits on error.
func Main(b Backend) {
	check := flag.Bool("check", false, "validate configuration and the agent's ACP startup, then exit")
	flag.Parse()
	logger, err := logging.New(os.Stderr, "info")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx := logging.IntoContext(context.Background(), logger)
	if err := run(ctx, b, *check); err != nil {
		logger.ErrorContext(ctx, "Causely "+b.Name()+" Harness stopped", "error", err)
		os.Exit(1)
	}
}

// loadConfiguration returns the compiled configuration and Agent Card: from
// kagent's bootstrap bundle in an Actor, or from ConfigEnv/AgentCardEnv.
func loadConfiguration(ctx context.Context) (configJSON, agentCardJSON []byte, err error) {
	if strings.TrimSpace(os.Getenv(contract.Environment)) != "" {
		bundle, err := bootstrap.FromEnvironment(ctx, os.Getenv)
		if err != nil {
			return nil, nil, fmt.Errorf("load kagent bootstrap: %w", err)
		}
		return bundle.ConfigJson, bundle.AgentCardJson, nil
	}
	if configJSON, err = requiredEnvironment(ConfigEnv); err != nil {
		return nil, nil, fmt.Errorf("%w (or %s from kagent)", err, contract.Environment)
	}
	if agentCardJSON, err = requiredEnvironment(AgentCardEnv); err != nil {
		return nil, nil, err
	}
	return configJSON, agentCardJSON, nil
}

func run(ctx context.Context, b Backend, check bool) error {
	configJSON, agentCardJSON, err := loadConfiguration(ctx)
	if err != nil {
		return err
	}
	var card a2atype.AgentCard
	if err := json.Unmarshal(agentCardJSON, &card); err != nil {
		return fmt.Errorf("decode Agent Card: %w", err)
	}
	if strings.TrimSpace(card.Name) == "" {
		return fmt.Errorf("Agent Card name is required")
	}
	config, err := DecodeAgentConfig(configJSON)
	if err != nil {
		return err
	}
	runtimeCfg, agent := config.GetRuntime(), config.GetAgent()
	logger, err := logging.New(os.Stderr, cmp.Or(runtimeCfg.GetLogLevel(), "info"))
	if err != nil {
		return err
	}
	ctx = logging.IntoContext(ctx, logger)

	pol, err := policy.Load(os.Getenv)
	if err != nil {
		return err
	}
	environ, env, err := PrepareProcessEnvironment(os.Environ(), secretsDir, HeaderSecretNames(agent), b.SecretEnvName)
	if err != nil {
		return err
	}

	providers, err := initTelemetry(ctx, card.Name)
	if err != nil {
		logger.ErrorContext(ctx, "failed to initialize telemetry", "error", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := providers.Shutdown(shutdownCtx); err != nil {
			logger.ErrorContext(ctx, "failed to shut down telemetry", "error", err)
		}
	}()

	l := Layout{DataDir: DataDir, Workspace: WorkspaceDir}
	if FileExists(SkillsDir) {
		l.SkillsDir = SkillsDir
	}
	if err := os.MkdirAll(l.Workspace, 0o700); err != nil {
		return fmt.Errorf("create %s workspace: %w", b.Name(), err)
	}
	model, err := b.Prepare(Input{Agent: agent, Policy: pol, Env: env, Layout: l})
	if err != nil {
		return err
	}
	logger.InfoContext(ctx, b.Name()+" configuration written",
		"action_mode", pol.ActionMode,
		"github_repo", pol.GitHubRepo, "github_token", env.GitHubToken,
		"tracing", providers.TracesEnabled())

	runner := newRunner(logger, b, l, append(environ, b.Environment(l)...), pol.TurnLimit)
	runner.model = model
	defer runner.Close()
	if check {
		if err := runner.Check(ctx); err != nil {
			return fmt.Errorf("check %s runtime: %w", b.Name(), err)
		}
		return nil
	}
	store, err := continuation.New(l.DataDir+"/adapter", strings.ToLower(b.Name()), validateSessionID)
	if err != nil {
		return fmt.Errorf("create continuation store: %w", err)
	}
	telemetry := runtimeTelemetry(model, os.Environ())
	executor, err := runtimea2a.New(runner, store, telemetry)
	if err != nil {
		return fmt.Errorf("create A2A executor: %w", err)
	}
	application, err := app.New(app.AppConfig{
		AgentCard: card, Port: privatePort, AppName: card.Name,
		ControlPlaneURL: runtimeCfg.GetControlPlaneUrl(), MaxContentLength: runtimeCfg.MaxContentLength,
		Logger: logger, Telemetry: telemetry, Flush: providers.ForceFlush,
		HandlerOpts: []a2asrv.RequestHandlerOption{a2asrv.WithExecutorContextInterceptor(startMetrics(providers.StartMetrics))},
	}, executor)
	if err != nil {
		return fmt.Errorf("construct private A2A app: %w", err)
	}
	return application.Run()
}

// startMetrics starts metrics on the first request, which runs after the
// Substrate snapshot restore (kagent's harnesses do the same).
type startMetrics func()

func (start startMetrics) Intercept(ctx context.Context, _ *a2asrv.ExecutorContext) (context.Context, error) {
	start()
	return ctx, nil
}

// DecodeAgentConfig parses the BYO configuration kagent compiles for the
// Actor (an ADKConfig: runtime settings plus the agent) with kagent's own
// protobuf contract.
func DecodeAgentConfig(raw []byte) (*configv1.ADKConfig, error) {
	var input configv1.ADKConfig
	if err := runtimeconfig.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.GetAgent() == nil {
		return nil, fmt.Errorf("the kagent configuration has no agent")
	}
	return &input, nil
}

func requiredEnvironment(name string) ([]byte, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	return []byte(value), nil
}

func validateSessionID(id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("ACP session ID is empty")
	}
	return nil
}
