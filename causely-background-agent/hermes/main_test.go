package main

import "testing"

func TestToolName(t *testing.T) {
	for title, want := range map[string]string{
		"terminal: kubectl get pods":        "terminal",
		"mcp__causely__get_issues":          "mcp__causely__get_issues",
		"read_file: /a: b":                  "read_file",
		"":                                  "tool",
		"mcp__causely__get_issues: {\"a\"}": "mcp__causely__get_issues",
	} {
		if got := toolName(title); got != want {
			t.Errorf("toolName(%q) = %q, want %q", title, got, want)
		}
	}
	if s, tool := mcpTool("mcp__causely__get_issues"); s != "causely" || tool != "get_issues" {
		t.Errorf("mcpTool = %q %q", s, tool)
	}
	for _, name := range []string{"terminal", "mcp__x", "mcp____y"} {
		if s, tool := mcpTool(name); s != "" || tool != "" {
			t.Errorf("mcpTool(%q) = %q %q", name, s, tool)
		}
	}
}
