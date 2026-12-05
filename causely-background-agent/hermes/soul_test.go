package main

import (
	"github.com/causely-oss/background-agents/causely-background-agent/internal/acpharness"
	"strings"
	"testing"
	"time"

	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"
)

func TestBuildSoulReflectsPolicy(t *testing.T) {
	t.Parallel()
	observe := buildSoul("Investigate.", policy.Policy{ActionMode: policy.ActionModeObserve}, acpharness.RuntimeEnv{})
	for _, want := range []string{"Investigate.", "Action mode: OBSERVE", "Source repository: none configured", "Never read or print Secret values"} {
		if !strings.Contains(observe, want) {
			t.Fatalf("observe SOUL missing %q:\n%s", want, observe)
		}
	}
	act := buildSoul("", policy.Policy{ActionMode: policy.ActionModeAct, GitHubRepo: "acme/shop", ScopeNamespaces: []string{"shop"}},
		acpharness.RuntimeEnv{GitHubToken: true})
	for _, want := range []string{"Action mode: ACT", "Scope: this deployment owns issues in namespaces shop", "gh repo clone acme/shop", "OUTCOME: out_of_scope"} {
		if !strings.Contains(act, want) {
			t.Fatalf("act SOUL missing %q:\n%s", want, act)
		}
	}
	if strings.HasPrefix(act, "\n") {
		t.Fatal("empty instruction should not leave leading blank lines")
	}
}

func TestBuildSoulLedger(t *testing.T) {
	t.Parallel()
	pol := policy.Policy{ActionMode: policy.ActionModeObserve, GitHubRepo: "acme/shop", Ledger: policy.LedgerGitHubIssue, DedupWindow: 24 * time.Hour, MaxPerSweep: 3}
	soul := buildSoul("", pol, acpharness.RuntimeEnv{GitHubToken: true})
	for _, want := range []string{"labeled `causely-investigation` in acme/shop", "causely-issue: <Causely ID>", "within the last 24h0m0s", "already_handled", "only GitHub writes you may make", "at most 3 issues"} {
		if !strings.Contains(soul, want) {
			t.Fatalf("SOUL missing %q:\n%s", want, soul)
		}
	}
	noToken := buildSoul("", pol, acpharness.RuntimeEnv{})
	if !strings.Contains(noToken, "Ledger: not available") {
		t.Fatalf("ledger without a token must be reported unavailable:\n%s", noToken)
	}
	scoped := buildSoul("", policy.Policy{ScopeNamespaces: []string{"shop"}, MaxPerSweep: 3}, acpharness.RuntimeEnv{})
	if !strings.Contains(scoped, "`causely.ai/namespace` label before calling any tool") || !strings.Contains(scoped, "namespace_names") {
		t.Fatalf("scope line should cover notification labels and sweeps:\n%s", scoped)
	}
}
