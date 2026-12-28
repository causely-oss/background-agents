package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/causely-oss/background-agents/causely-background-agent/internal/acpharness"
	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"
	runtimeconfig "github.com/kagent-dev/kagent/go/adk/pkg/config"
	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

// agentFromKagent round-trips an agent through kagent's own BYO wire format
// (runtimeconfig.Marshal of an ADKConfig), as the Actor receives it.
func agentFromKagent(t *testing.T, agent *configv1.ADKAgentConfig) *configv1.ADKAgentConfig {
	t.Helper()
	raw, err := runtimeconfig.Marshal(&configv1.ADKConfig{
		Runtime: &configv1.ADKRuntimeConfig{ControlPlaneUrl: "http://kagent-controller.kagent:8083"},
		Agent:   agent,
	})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := acpharness.DecodeAgentConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	return decoded.GetAgent()
}

func causelyAgent(model *configv1.ADKModelConfig) *configv1.ADKAgentConfig {
	return &configv1.ADKAgentConfig{
		Name: "causely_investigator", Instruction: "Investigate Causely issues.", Model: model,
		HttpTools: []*configv1.ADKHTTPMCPServerConfig{{
			Params: &configv1.ADKHTTPConnectionParams{
				Url:     "https://api.causely.app/mcp",
				Headers: map[string]string{"Authorization": "__KAGENT_ENV[KAGENT_CREDENTIAL_ABC123]__"},
				Timeout: durationpb.New(2 * time.Minute),
			},
			Tools: []string{"get_issues", "get_issue_details"},
		}},
	}
}

var anthropic = &configv1.ADKModelConfig{Model: "claude-opus-5-5", Provider: &configv1.ADKModelConfig_Anthropic{Anthropic: &configv1.ADKAnthropic{}}}

func TestMaterializeAnthropicWithCauselyMCP(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	l := acpharness.Layout{DataDir: root, Workspace: filepath.Join(root, "work"), SkillsDir: "/opt/causely/skills"}
	pol := policy.Policy{ActionMode: policy.ActionModeObserve, GitHubRepo: "acme/shop", MaxPerSweep: 3}
	env := acpharness.RuntimeEnv{AnthropicKey: true, GitHubToken: true}

	cfg, err := materializeOpenCodeConfig(agentFromKagent(t, causelyAgent(anthropic)), pol, env, l)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "anthropic/claude-opus-5-5" || cfg.SmallModel != cfg.Model || cfg.Update != "disable" ||
		cfg.Providers["anthropic"].Settings.APIKey != "{env:ANTHROPIC_API_KEY}" || cfg.Providers["anthropic"].Models["claude-opus-5-5"].Name != "claude-opus-5-5" {
		t.Fatalf("model/provider: %+v", cfg)
	}
	// Only the ModelConfig's provider: no fallback to OpenCode's hosted models.
	if !slices.Equal(cfg.Policies, []openCodePermission{
		{Action: "provider.use", Resource: "*", Effect: "deny"},
		{Action: "provider.use", Resource: "anthropic", Effect: "allow"},
	}) {
		t.Fatalf("policies: %+v", cfg.Policies)
	}
	server := cfg.MCP.Servers["causely"]
	if server.Type != "remote" || server.URL != "https://api.causely.app/mcp" || server.OAuth || server.CodeMode ||
		server.Headers["Authorization"] != "{env:KAGENT_CREDENTIAL_ABC123}" || server.Timeout.Execution != 120000 {
		t.Fatalf("causely server: %+v", server)
	}
	if !slices.Equal(cfg.Skills, []string{"/opt/causely/skills"}) {
		t.Fatalf("skills: %v", cfg.Skills)
	}

	// The written file is what OpenCode reads, with no credential in it.
	raw, err := os.ReadFile(filepath.Join(configDir(l), "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var written map[string]any
	if err := json.Unmarshal(raw, &written); err != nil {
		t.Fatal(err)
	}
	if written["$schema"] != openCodeSchema || strings.Contains(string(raw), "sk-") {
		t.Fatalf("opencode.json: %s", raw)
	}
	// The investigator is the default primary agent, with the AgentTemplate
	// prompt and the deployment policy as its system prompt.
	system := cfg.Agents[cfg.DefaultAgent].System
	if cfg.DefaultAgent != agentName || cfg.Agents[agentName].Mode != "primary" {
		t.Fatalf("agent: %q %+v", cfg.DefaultAgent, cfg.Agents)
	}
	for _, want := range []string{"Investigate Causely issues.", "Action mode: OBSERVE", "gh repo clone acme/shop"} {
		if !strings.Contains(system, want) {
			t.Fatalf("system prompt missing %q:\n%s", want, system)
		}
	}
}

func TestPermissions(t *testing.T) {
	t.Parallel()
	rules := permissions(policy.Policy{ActionMode: policy.ActionModeObserve}, map[string][]string{"causely": {"get_issues"}})
	has := func(r openCodePermission) bool { return slices.Contains(rules, r) }
	for _, want := range []openCodePermission{
		{Action: "shell", Resource: "*gh_token*", Effect: "deny"},
		{Action: "shell", Resource: "*GH_TOKEN*", Effect: "deny"},
		{Action: "shell", Resource: "*git* push*--force*", Effect: "deny"},
		{Action: "question", Resource: "*", Effect: "deny"},
	} {
		if !has(want) {
			t.Fatalf("missing %+v", want)
		}
	}
	// The allowlist: deny the server's tools, then allow the listed ones,
	// in that order (the last matching rule wins).
	deny := slices.Index(rules, openCodePermission{Action: "causely_*", Resource: "*", Effect: "deny"})
	allow := slices.Index(rules, openCodePermission{Action: "causely_get_issues", Resource: "*", Effect: "allow"})
	if deny < 0 || allow < deny {
		t.Fatalf("allowlist rules out of order: deny=%d allow=%d", deny, allow)
	}
	// Observe mode blocks pushes and PRs (policy.DenyPatterns).
	if !has(openCodePermission{Action: "shell", Resource: "*git* push*", Effect: "deny"}) {
		t.Fatalf("observe mode must deny git push: %+v", rules)
	}
}

func TestMapModelErrors(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		model *configv1.ADKModelConfig
		env   acpharness.RuntimeEnv
		want  string
	}{
		"no model":         {nil, acpharness.RuntimeEnv{}, "no modelConfig"},
		"anthropic no key": {anthropic, acpharness.RuntimeEnv{}, "ANTHROPIC_API_KEY"},
		"passthrough":      {&configv1.ADKModelConfig{Model: "m", ApiKeyPassthrough: true, Provider: &configv1.ADKModelConfig_Anthropic{Anthropic: &configv1.ADKAnthropic{}}}, acpharness.RuntimeEnv{AnthropicKey: true}, "apiKeyPassthrough"},
	} {
		if err := mapModel(tc.model, tc.env, &openCodeConfig{}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want error containing %q", name, err, tc.want)
		}
	}
	var out openCodeConfig
	openai := &configv1.ADKModelConfig{Model: "gpt-5", Provider: &configv1.ADKModelConfig_Openai{Openai: &configv1.ADKOpenAI{BaseUrl: "https://proxy/v1"}}}
	if err := mapModel(openai, acpharness.RuntimeEnv{OpenAIKey: true}, &out); err != nil || out.Model != "openai/gpt-5" ||
		out.Providers["openai"].Settings.BaseURL != "https://proxy/v1" ||
		out.Providers["openai"].Settings.Transport != "http" {
		t.Fatalf("openai: %+v %v", out, err)
	}
}

func TestMCPTool(t *testing.T) {
	t.Parallel()
	o := &openCode{servers: []string{"causely_mcp", "causely"}}
	for name, want := range map[string][2]string{
		"causely_get_issues":     {"causely", "get_issues"},
		"causely_mcp_get_issues": {"causely_mcp", "get_issues"},
		"bash":                   {"", ""},
		"causely_":               {"", ""},
	} {
		if s, tool := o.MCPTool(name); s != want[0] || tool != want[1] {
			t.Errorf("MCPTool(%q) = %q %q, want %v", name, s, tool, want)
		}
	}
}
