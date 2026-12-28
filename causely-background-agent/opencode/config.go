package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/causely-oss/background-agents/causely-background-agent/internal/acpharness"
	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"
	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
)

// openCodeConfig is the subset of OpenCode's configuration (the V2 schema of
// OpenCode 2.x, https://opencode.ai/config.json) this harness writes as the
// global config, $HOME/.config/opencode/opencode.json. The harness also sets
// OPENCODE_DISABLE_PROJECT_CONFIG, so a cloned repository's opencode.json
// cannot widen the permissions below.
type openCodeConfig struct {
	Schema string `json:"$schema"`
	Update string `json:"update"`
	Model  string `json:"model"`
	// SmallModel is the model OpenCode uses for background work such as
	// session titles. Left unset it picks a default model of the provider
	// (gpt-6-luna for OpenAI in 2.3.0); it is set to Model so every call
	// goes to the ModelConfig's model.
	SmallModel string                      `json:"small_model"`
	Providers  map[string]openCodeProvider `json:"providers,omitempty"`
	MCP        *openCodeMCP                `json:"mcp,omitempty"`
	// DefaultAgent and Agents make the investigator a primary agent whose
	// system prompt is the AgentTemplate prompt plus the deployment policy,
	// in place of OpenCode's interactive coding assistant prompt (whose
	// "ask the user" habits an unattended run cannot use). OpenCode still
	// adds its model and tool context after it, and loads AGENTS.md.
	DefaultAgent string                   `json:"default_agent"`
	Agents       map[string]openCodeAgent `json:"agents"`
	Skills       []string                 `json:"skills,omitempty"`
	Permissions  []openCodePermission     `json:"permissions"`
	// Policies limits OpenCode to the ModelConfig's provider. Without it,
	// a model OpenCode does not recognise makes it fall back to its own
	// hosted models, sending the investigation to a third party (blocked by
	// Substrate egress, but it should not be tried).
	Policies []openCodePermission `json:"policies"`
}

type openCodeAgent struct {
	Description string `json:"description"`
	Mode        string `json:"mode"`
	System      string `json:"system"`
}

type openCodeProvider struct {
	Settings openCodeProviderSettings `json:"settings"`
	// Models declares the ModelConfig's model, so a model missing from
	// OpenCode's built-in catalog is still accepted rather than replaced.
	Models map[string]openCodeModel `json:"models"`
}

type openCodeModel struct {
	Name string `json:"name"`
}

type openCodeProviderSettings struct {
	// APIKey is "{env:ANTHROPIC_API_KEY}" or "{env:OPENAI_API_KEY}": under
	// Substrate a placeholder the egress gateway replaces with the
	// ModelConfig's key.
	APIKey  string `json:"apiKey"`
	BaseURL string `json:"baseURL,omitempty"`
	// Transport is "http" for OpenAI: OpenCode otherwise streams the
	// Responses API over a WebSocket, which stalls behind Substrate's egress
	// gateway.
	Transport string `json:"transport,omitempty"`
}

type openCodeMCP struct {
	Servers map[string]openCodeMCPServer `json:"servers"`
}

type openCodeMCPServer struct {
	Type    string            `json:"type"` // always "remote"
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	// OAuth is off: credentials come from kagent's headers, and nobody is
	// there to complete an OAuth flow.
	OAuth bool `json:"oauth"`
	// CodeMode is off so the model calls each MCP tool directly, as
	// <server>_<tool>, instead of writing code against tools.<server> in
	// OpenCode's execute tool. That is how the prompt and skill name the
	// Causely tools, and it keeps each call a separate execute_tool span.
	CodeMode bool             `json:"codemode"`
	Timeout  *openCodeTimeout `json:"timeout,omitempty"`
}

type openCodeTimeout struct {
	Execution int64 `json:"execution,omitempty"` // milliseconds
}

// openCodePermission is one rule. The last matching rule wins, any deny
// among the resources of one operation denies, and "ask" goes to the ACP
// client, which rejects every request.
type openCodePermission struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

const (
	openCodeSchema = "https://opencode.ai/config.json"
	// agentName is the primary agent the harness defines and selects.
	agentName = "causely"
)

func configDir(l acpharness.Layout) string { return filepath.Join(l.DataDir, ".config", "opencode") }

// materializeOpenCodeConfig writes the global OpenCode configuration and
// returns it.
func materializeOpenCodeConfig(agent *configv1.ADKAgentConfig, pol policy.Policy, env acpharness.RuntimeEnv, l acpharness.Layout) (*openCodeConfig, error) {
	output, err := buildOpenCodeConfig(agent, pol, env, l)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(configDir(l), 0o700); err != nil {
		return nil, fmt.Errorf("create OpenCode config directory: %w", err)
	}
	contents, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal OpenCode configuration: %w", err)
	}
	if err := os.WriteFile(filepath.Join(configDir(l), "opencode.json"), contents, 0o600); err != nil {
		return nil, fmt.Errorf("write OpenCode configuration: %w", err)
	}
	return output, nil
}

func buildOpenCodeConfig(agent *configv1.ADKAgentConfig, pol policy.Policy, env acpharness.RuntimeEnv, l acpharness.Layout) (*openCodeConfig, error) {
	output := &openCodeConfig{
		Schema: openCodeSchema, Update: "disable", DefaultAgent: agentName,
		Agents: map[string]openCodeAgent{agentName: {
			Description: "Investigates Causely issues", Mode: "primary",
			System: buildSystemPrompt(agent.GetInstruction(), pol, env),
		}},
	}
	if err := mapModel(agent.GetModel(), env, output); err != nil {
		return nil, err
	}
	servers, allowed, err := mapMCPServers(agent)
	if err != nil {
		return nil, err
	}
	if len(servers) > 0 {
		output.MCP = &openCodeMCP{Servers: servers}
	}
	if l.SkillsDir != "" {
		output.Skills = []string{l.SkillsDir}
	}
	output.Permissions = permissions(pol, allowed)
	return output, nil
}

// buildSystemPrompt is the AgentTemplate prompt followed by the deployment
// policy, which comes last so it wins over anything the prompt says about
// mode (the equivalent of Hermes' SOUL.md).
func buildSystemPrompt(instruction string, pol policy.Policy, env acpharness.RuntimeEnv) string {
	var b strings.Builder
	if s := strings.TrimSpace(instruction); s != "" {
		b.WriteString(s)
		b.WriteString("\n\n")
	}
	b.WriteString(policy.DeploymentPolicy(pol, policy.RuntimeCaps{GitHubToken: env.GitHubToken, Enforced: true}))
	return b.String()
}

func mapModel(model *configv1.ADKModelConfig, env acpharness.RuntimeEnv, output *openCodeConfig) error {
	if model == nil {
		return fmt.Errorf("the AgentTemplate has no modelConfig; OpenCode needs an Anthropic or OpenAI ModelConfig")
	}
	if model.GetApiKeyPassthrough() {
		return fmt.Errorf("ModelConfig apiKeyPassthrough is not supported by the OpenCode harness")
	}
	name := strings.TrimSpace(model.GetModel())
	if name == "" {
		return fmt.Errorf("the ModelConfig has no model name")
	}
	switch {
	case model.GetAnthropic() != nil:
		if !env.AnthropicKey {
			return fmt.Errorf("ANTHROPIC_API_KEY is not set; set apiKeySecret on the Anthropic ModelConfig")
		}
		setProvider(output, "anthropic", name, openCodeProviderSettings{
			APIKey: "{env:ANTHROPIC_API_KEY}", BaseURL: model.GetAnthropic().GetBaseUrl(),
		})
		return nil
	case model.GetOpenai() != nil:
		if !env.OpenAIKey {
			return fmt.Errorf("OPENAI_API_KEY is not set; set apiKeySecret on the OpenAI ModelConfig")
		}
		setProvider(output, "openai", name, openCodeProviderSettings{
			APIKey: "{env:OPENAI_API_KEY}", BaseURL: model.GetOpenai().GetBaseUrl(), Transport: "http",
		})
		return nil
	default:
		return fmt.Errorf("the OpenCode harness supports Anthropic and OpenAI ModelConfigs, got %T", model.GetProvider())
	}
}

// setProvider makes provider/model the only model OpenCode uses: the
// default and the small model, declared on the provider, and the only
// provider allowed.
func setProvider(output *openCodeConfig, provider, model string, settings openCodeProviderSettings) {
	output.Model = provider + "/" + model
	output.SmallModel = output.Model
	output.Providers = map[string]openCodeProvider{provider: {
		Settings: settings, Models: map[string]openCodeModel{model: {Name: model}},
	}}
	output.Policies = []openCodePermission{
		{Action: "provider.use", Resource: "*", Effect: "deny"},
		{Action: "provider.use", Resource: provider, Effect: "allow"},
	}
}

// mapMCPServers maps kagent's HTTP MCP servers to OpenCode remote servers,
// and returns each server's tool allowlist (nil: every tool). OpenCode has
// no per-server tool list, so the allowlist becomes permission rules.
func mapMCPServers(agent *configv1.ADKAgentConfig) (map[string]openCodeMCPServer, map[string][]string, error) {
	if len(agent.GetSseTools()) > 0 {
		return nil, nil, fmt.Errorf("OpenCode supports streamable HTTP MCP servers only; use protocol STREAMABLE_HTTP on the RemoteMCPServer")
	}
	if len(agent.GetHttpTools()) == 0 {
		return nil, nil, nil
	}
	servers := map[string]openCodeMCPServer{}
	allowed := map[string][]string{}
	for _, tool := range agent.GetHttpTools() {
		p := tool.GetParams()
		name, err := acpharness.MCPServerName(p.GetUrl(), func(n string) bool { _, ok := servers[n]; return ok })
		if err != nil {
			return nil, nil, err
		}
		if p.GetTlsInsecureSkipVerify() || p.GetTlsCaCertPath() != "" {
			return nil, nil, fmt.Errorf("RemoteMCPServer %s: custom TLS settings are not supported by the OpenCode harness", p.GetUrl())
		}
		server := openCodeMCPServer{
			Type: "remote", URL: p.GetUrl(),
			Headers: acpharness.TranslateHeaders(p.GetHeaders(), func(env string) string { return "{env:" + env + "}" }),
		}
		if ms := p.GetTimeout().AsDuration().Milliseconds(); ms > 0 {
			server.Timeout = &openCodeTimeout{Execution: ms}
		}
		servers[name] = server
		if len(tool.GetTools()) > 0 {
			allowed[name] = append([]string(nil), tool.GetTools()...)
		}
	}
	return servers, allowed, nil
}

// permissions turns the deployment policy into OpenCode permission rules:
//
//   - every policy deny glob blocks matching shell commands. The globs are
//     lower case and Hermes matches them case-insensitively; OpenCode
//     matches as written, so each is also added in upper case, which
//     covers environment variable names (GH_TOKEN);
//   - an MCP server with a tool allowlist has its other tools denied
//     (<server>_*), then each listed tool allowed (the last match wins);
//   - questions are denied: nobody is there to answer.
//
// OpenCode's base policy allows everything else (files, shell, web), as the
// Hermes harness does; the credentials are the real boundary.
func permissions(pol policy.Policy, allowed map[string][]string) []openCodePermission {
	var rules []openCodePermission
	for _, glob := range policy.DenyPatterns(pol) {
		for _, resource := range caseVariants(glob) {
			rules = append(rules, openCodePermission{Action: "shell", Resource: resource, Effect: "deny"})
		}
	}
	servers := make([]string, 0, len(allowed))
	for server := range allowed {
		servers = append(servers, server)
	}
	slices.Sort(servers)
	for _, server := range servers {
		rules = append(rules, openCodePermission{Action: server + "_*", Resource: "*", Effect: "deny"})
		for _, tool := range allowed[server] {
			rules = append(rules, openCodePermission{Action: server + "_" + tool, Resource: "*", Effect: "allow"})
		}
	}
	return append(rules, openCodePermission{Action: "question", Resource: "*", Effect: "deny"})
}

func caseVariants(glob string) []string {
	if upper := strings.ToUpper(glob); upper != glob {
		return []string{glob, upper}
	}
	return []string{glob}
}
