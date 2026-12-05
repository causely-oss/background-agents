package main

import (
	"github.com/causely-oss/background-agents/causely-background-agent/internal/acpharness"
	"strings"

	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"
)

// buildSoul renders $HERMES_HOME/SOUL.md: the AgentTemplate system prompt
// followed by a section generated from Harness policy. The generated section
// comes last so it wins over anything the template says about mode, and it
// only states facts the harness also enforces (approvals.deny, credentials).
func buildSoul(instruction string, pol policy.Policy, env acpharness.RuntimeEnv) string {
	var b strings.Builder
	if s := strings.TrimSpace(instruction); s != "" {
		b.WriteString(s)
		b.WriteString("\n\n")
	}
	b.WriteString(policy.DeploymentPolicy(pol, policy.RuntimeCaps{GitHubToken: env.GitHubToken, Enforced: true}))
	return b.String()
}
