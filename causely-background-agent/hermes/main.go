// Command causely-hermes is the kagent BYO Harness for Hermes Agent: the
// shared ACP harness (internal/acpharness) with a Hermes backend, which
// turns kagent's configuration into Hermes' config.yaml and SOUL.md and
// names Hermes' tool calls for kagent's spans. All investigation behavior
// lives in the AgentTemplate system prompt and the skill baked into the
// image.
package main

import (
	"path/filepath"
	"strings"

	"github.com/causely-oss/background-agents/causely-background-agent/internal/acpharness"
)

func main() { acpharness.Main(hermes{}) }

type hermes struct{}

func (hermes) Name() string { return "Hermes" }

func (hermes) Command() []string { return []string{"hermes", "acp"} }

func (hermes) Environment(l acpharness.Layout) []string {
	return []string{"HERMES_HOME=" + hermesHome(l)}
}

// SecretEnvName is hermesSecretEnvName: Hermes strips AUXILIARY_*_API_KEY
// from every subprocess it spawns.
func (hermes) SecretEnvName(name string) string { return hermesSecretEnvName(name) }

func (hermes) Prepare(in acpharness.Input) (acpharness.Model, error) {
	cfg, err := materializeHermesConfig(in.Agent, in.Policy, in.Env, in.Layout)
	if err != nil {
		return acpharness.Model{}, err
	}
	return acpharness.Model{Provider: cfg.Model.Provider, Name: cfg.Model.Default, BaseURL: cfg.Model.BaseURL}, nil
}

// ToolCall reports the bare Hermes tool name; the redacted preview Hermes
// puts in the title is an argument when Hermes sends no raw input.
func (hermes) ToolCall(title, _ string, rawInput any) (string, map[string]any) {
	name := toolName(title)
	arguments, _ := rawInput.(map[string]any)
	if arguments == nil {
		if preview := toolPreview(title); preview != "" {
			arguments = map[string]any{"preview": preview}
		}
	}
	return name, arguments
}

func (hermes) MCPTool(name string) (string, string) { return mcpTool(name) }

func hermesHome(l acpharness.Layout) string { return filepath.Join(l.DataDir, "hermes") }

// toolName recovers the Hermes tool name from an ACP tool call title, which
// Hermes builds as "<tool_name>: <preview>" (acp_adapter/tools.py
// build_tool_title), or the bare tool name.
func toolName(title string) string {
	name, _, _ := strings.Cut(title, ": ")
	name = strings.TrimSpace(name)
	if name == "" {
		return "tool"
	}
	return name
}

// toolPreview is the redacted argument summary Hermes puts in the title.
func toolPreview(title string) string {
	_, preview, _ := strings.Cut(title, ": ")
	return strings.TrimSpace(preview)
}

const mcpToolPrefix = "mcp__"

// mcpTool splits an MCP tool name (Hermes names them mcp__<server>__<tool>,
// tools/mcp_tool_schema.py) into server and tool, or returns "" for both.
func mcpTool(name string) (server, tool string) {
	rest, ok := strings.CutPrefix(name, mcpToolPrefix)
	if !ok {
		return "", ""
	}
	server, tool, ok = strings.Cut(rest, "__")
	if !ok || server == "" || tool == "" {
		return "", ""
	}
	return server, tool
}
