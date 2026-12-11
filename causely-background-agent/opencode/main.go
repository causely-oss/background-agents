// Command causely-opencode is the kagent BYO Harness for OpenCode, the agent
// runtime of Open-Inspect (../../open-inspect): the shared ACP harness
// (internal/acpharness) with an OpenCode backend, which turns kagent's
// configuration into OpenCode's global opencode.json and an instructions
// file, and names OpenCode's tool calls for kagent's spans.
package main

import (
	"slices"
	"strings"

	"github.com/causely-oss/background-agents/causely-background-agent/internal/acpharness"
)

func main() { acpharness.Main(&openCode{}) }

type openCode struct {
	// servers are the configured MCP server names, longest first, for
	// splitting OpenCode's <server>_<tool> names (a server name can itself
	// contain "_").
	servers []string
}

func (*openCode) Name() string { return "OpenCode" }

func (*openCode) Command() []string { return []string{"opencode", "acp"} }

// Environment keeps OpenCode to the configuration this harness writes: no
// project config from a cloned repository (it could widen permissions), no
// Claude Code compatibility files or skills from it. (Update checks are off
// in the global config, "update": "disable".)
func (*openCode) Environment(acpharness.Layout) []string {
	return []string{
		"OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_DISABLE_CLAUDE_CODE=1",
	}
}

// SecretEnvName keeps kagent's credential variable names: OpenCode reads
// them through {env:NAME} in the MCP headers. Under Substrate they hold only
// the egress placeholder.
func (*openCode) SecretEnvName(name string) string { return name }

func (o *openCode) Prepare(in acpharness.Input) (acpharness.Model, error) {
	cfg, err := materializeOpenCodeConfig(in.Agent, in.Policy, in.Env, in.Layout)
	if err != nil {
		return acpharness.Model{}, err
	}
	if cfg.MCP != nil {
		for name := range cfg.MCP.Servers {
			o.servers = append(o.servers, name)
		}
		slices.SortFunc(o.servers, func(a, b string) int { return len(b) - len(a) })
	}
	provider, model, _ := strings.Cut(cfg.Model, "/")
	return acpharness.Model{Provider: provider, Name: model, BaseURL: cfg.Providers[provider].Settings.BaseURL}, nil
}

// ToolCall names the call after its ACP title, and passes OpenCode's raw
// input as the arguments.
func (*openCode) ToolCall(title, _ string, rawInput any) (string, map[string]any) {
	name := strings.TrimSpace(title)
	if name == "" {
		name = "tool"
	}
	arguments, _ := rawInput.(map[string]any)
	return name, arguments
}

// MCPTool splits OpenCode's <server>_<tool> MCP tool names.
func (o *openCode) MCPTool(name string) (string, string) {
	for _, server := range o.servers {
		if tool, ok := strings.CutPrefix(name, server+"_"); ok && tool != "" {
			return server, tool
		}
	}
	return "", ""
}
