package policy

import (
	"fmt"
	"strings"
)

// RuntimeCaps is what the runtime running the investigator can do, as far as
// the deployment-policy section needs to know.
type RuntimeCaps struct {
	// GitHubToken is true when requests to GitHub carry a credential.
	GitHubToken bool
	// Enforced is true for this repository's ACP harness images (hermes,
	// opencode): gh is installed (through the wrapper) and the harness
	// enforces the policy with the agent's own command deny rules (Hermes
	// approvals.deny, OpenCode permissions). kagent's built-in Claude, Codex
	// and ADK images have git but no gh and no deny rules, so there the
	// policy is advisory and the credentials are the only enforcement.
	Enforced bool
}

// DeploymentPolicy renders the "Deployment policy" section. The ACP harness
// (hermes, opencode) appends it to the prompt at startup; for kagent's built-in
// harnesses it is rendered ahead of time into deploy/kagent/<variant>/
// deployment-policy.md (see TestBuiltinDeploymentPolicies) and included by
// the AgentTemplate's prompt template.
func DeploymentPolicy(pol Policy, rt RuntimeCaps) string {
	var b strings.Builder
	b.WriteString("## Deployment policy (set by the Harness operator; takes precedence over the text above)\n\n")

	switch {
	case pol.Acting():
		b.WriteString("- Action mode: ACT. When the outcome is a code fix, you may push a branch and open a pull request with `gh pr create`. Never push to the default branch and never merge.\n")
	case rt.Enforced:
		b.WriteString("- Action mode: OBSERVE. Investigate fully and report what you would do, but do not push branches, open or comment on pull requests, or call write endpoints. For a code fix, put the exact unified diff, PR title and PR body in your final answer instead. These commands are blocked by the harness.\n")
	default:
		b.WriteString("- Action mode: OBSERVE. Investigate fully and report what you would do, but do not push branches, open or comment on pull requests, or call write endpoints, including the write tools of any MCP server. For a code fix, put the exact unified diff, PR title and PR body in your final answer instead. The credentials this deployment holds are meant for reading; do not try to work around one that refuses a write.\n")
	}

	switch {
	case pol.GitHubRepo != "" && rt.GitHubToken && rt.Enforced:
		fmt.Fprintf(&b, "- Source repository: %s. Clone it with `gh repo clone %s repo -- --depth=50` into your workspace and search it locally with `rg` or your search tools, which is much faster than walking directories.\n", pol.GitHubRepo, pol.GitHubRepo)
	case pol.GitHubRepo != "" && rt.GitHubToken:
		fmt.Fprintf(&b, "- Source repository: %s. Clone it with `git clone --depth=50 https://github.com/%s.git repo` into your workspace (for a private repository the egress gateway adds the credential) and search it locally with `rg` or `grep -rn`, which is much faster than walking directories. There is no `gh` CLI.\n", pol.GitHubRepo, pol.GitHubRepo)
	case pol.GitHubRepo != "":
		fmt.Fprintf(&b, "- Source repository: %s, but no GitHub token is configured. If it is public you may clone it read-only; you cannot open a pull request.\n", pol.GitHubRepo)
	default:
		b.WriteString("- Source repository: none configured. You cannot verify or fix code; limit yourself to immediate remediation or no action needed.\n")
	}

	if len(pol.ScopeNamespaces) > 0 {
		fmt.Fprintf(&b, "- Scope: this deployment owns issues in namespaces %s. When the message carries the Causely notification JSON, check its `causely.ai/namespace` label before calling any tool; otherwise check the entity's namespace from the first Causely call. If it is outside these namespaces, stop with OUTCOME: out_of_scope. In a sweep, pass these as namespace_names to get_issues.\n", strings.Join(pol.ScopeNamespaces, ", "))
	}

	switch {
	case pol.LedgerEnabled() && rt.GitHubToken && rt.Enforced:
		fmt.Fprintf(&b, "- Ledger: GitHub issues labeled `%s` in %s, one per Causely issue, each body containing `causely-issue: <Causely ID>`. Follow the ledger steps in the skill: check it before investigating, claim the issue, and record the outcome. Skip (OUTCOME: already_handled) an issue whose ledger entry was claimed or updated within the last %s, or that has an open fix PR, unless the message says `force`.%s\n",
			LedgerLabel, pol.GitHubRepo, pol.DedupWindow, observeLedgerNote(pol))
	default:
		b.WriteString("- Ledger: not available in this deployment, so you cannot tell whether an issue was already investigated. Investigate what you are given; in a sweep, still respect the per-sweep limit.\n")
	}
	fmt.Fprintf(&b, "- Sweep size: a sweep investigates at most %d issues; list the rest as not investigated.\n", pol.MaxPerSweep)
	b.WriteString("- Never read or print Secret values or credentials, including your own tokens. A Secret's key names are the most you may look at.\n")
	return b.String()
}

func observeLedgerNote(pol Policy) string {
	if pol.Acting() {
		return ""
	}
	return " In OBSERVE mode the ledger issue and its comments are the only GitHub writes you may make."
}
