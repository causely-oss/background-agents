package policy

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadPolicyDefaultsToObserve(t *testing.T) {
	t.Parallel()
	p, err := Load(envFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if p.ActionMode != ActionModeObserve || p.Acting() {
		t.Fatalf("unexpected default policy: %+v", p)
	}
}

func TestLoadPolicyActMode(t *testing.T) {
	t.Parallel()
	p, err := Load(envFrom(map[string]string{EnvActionMode: "ACT", EnvGitHubRepo: "acme/shop", EnvScopeNamespaces: " shop, payments ,"}))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Acting() || p.GitHubRepo != "acme/shop" || strings.Join(p.ScopeNamespaces, ",") != "shop,payments" {
		t.Fatalf("unexpected act policy: %+v", p)
	}
}

// The investigator has no cluster access. A Harness env that still sets the
// former kubectl and kubeconfig variables must fail at startup, not be
// ignored, so nobody believes an old restart/scale gate is still in effect.
func TestLoadPolicyRejectsClusterAccess(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"CAUSELY_ALLOW_KUBE_MUTATIONS", "CAUSELY_KUBE_API_SERVER", "KUBECONFIG_DATA"} {
		_, err := Load(envFrom(map[string]string{name: "true"}))
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "no cluster access") {
			t.Errorf("%s: got %v, want a no-longer-supported error", name, err)
		}
	}
	if _, err := Load(envFrom(map[string]string{"CAUSELY_ALLOW_KUBE_MUTATIONS": " "})); err != nil {
		t.Fatalf("a blank value is not set: %v", err)
	}
}

func TestLoadPolicyMaxTurnDuration(t *testing.T) {
	t.Parallel()
	p, _ := Load(envFrom(nil))
	if p.MaxTurnDuration != DefaultMaxTurnDuration {
		t.Fatalf("default: %v", p.MaxTurnDuration)
	}
	p, err := Load(envFrom(map[string]string{EnvMaxTurnDuration: "0"}))
	if err != nil || p.MaxTurnDuration != 0 {
		t.Fatalf("0 should disable the limit: %v %v", p.MaxTurnDuration, err)
	}
	p, err = Load(envFrom(map[string]string{EnvMaxTurnDuration: "45m"}))
	if err != nil || p.MaxTurnDuration.Minutes() != 45 {
		t.Fatalf("45m: %v %v", p.MaxTurnDuration, err)
	}
}

func TestLoadPolicyRejectsInvalid(t *testing.T) {
	t.Parallel()
	for name, env := range map[string]map[string]string{
		"duration":  {EnvMaxTurnDuration: "-5m"},
		"mode":      {EnvActionMode: "yolo"},
		"repo":      {EnvGitHubRepo: "https://github.com/acme/shop"},
		"namespace": {EnvScopeNamespaces: "Shop_Prod"},
	} {
		if _, err := Load(envFrom(env)); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}

// fnmatchcase reproduces Python's fnmatch.fnmatchcase for the subset of glob
// syntax DenyPatterns uses (* and literal text). Hermes lower-cases both the
// command and the pattern before matching.
func fnmatchcase(name, pattern string) bool {
	var b strings.Builder
	b.WriteString("(?s)^")
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String()).MatchString(name)
}

func denied(p Policy, command string) bool {
	for _, pattern := range DenyPatterns(p) {
		if fnmatchcase(strings.ToLower(command), strings.ToLower(pattern)) {
			return true
		}
	}
	return false
}

func TestDenyPatterns(t *testing.T) {
	t.Parallel()
	observe := Policy{ActionMode: ActionModeObserve}
	act := Policy{ActionMode: ActionModeAct}

	cases := []struct {
		command string
		policy  Policy
		deny    bool
	}{
		// Investigation stays possible in every mode.
		{"gh repo clone acme/shop repo -- --depth=50", observe, false},
		{"rg -n 'BRPop(' repo/", observe, false},
		{"gh pr list --repo acme/shop --state merged --limit 5", observe, false},
		{"gh api repos/acme/shop/commits?per_page=5", observe, false},
		{"git diff", observe, false},

		// Observe mode: no writes to GitHub.
		{"git push -u origin causely/fix-123", observe, true},
		{"gh pr create --title fix --body x", observe, true},
		{"gh api -X POST repos/acme/shop/pulls", observe, true},
		{"gh api repos/acme/shop/issues -f title=x", observe, true},
		{"gh pr comment 12 --body hi", observe, true},

		// Act mode: PRs allowed, default branch and merges are not.
		{"git push -u origin causely/fix-123", act, false},
		{"gh pr create --title fix --body x", act, false},
		{"git push origin main", act, true},
		{"git push origin HEAD:main", act, true},
		{"git push --force origin causely/fix-123", act, true},
		{"gh pr merge 12 --squash", act, true},

		// Credentials, in every mode.
		{"echo $GH_TOKEN", act, true},
		{"echo $ANTHROPIC_API_KEY", observe, true},
		{"gh auth token", act, true},
		{"cat /var/run/secrets/kubernetes.io/serviceaccount/token", act, true},
		{"cat /proc/self/environ", observe, true},
	}
	for _, tc := range cases {
		if got := denied(tc.policy, tc.command); got != tc.deny {
			t.Errorf("mode=%s %q: denied=%v, want %v", tc.policy.ActionMode, tc.command, got, tc.deny)
		}
	}
}

func TestLoadPolicySweepAndLedger(t *testing.T) {
	t.Parallel()
	p, err := Load(envFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxPerSweep != DefaultMaxPerSweep || p.MaxSweepDuration != DefaultMaxSweepDuration ||
		p.DedupWindow != DefaultDedupWindow || p.Ledger != LedgerGitHubIssue || p.LedgerEnabled() {
		t.Fatalf("defaults: %+v (ledger needs a repo to be enabled)", p)
	}
	p, err = Load(envFrom(map[string]string{EnvGitHubRepo: "acme/shop", EnvMaxPerSweep: "5", EnvDedupWindow: "6h", EnvLedger: "OFF"}))
	if err != nil || p.MaxPerSweep != 5 || p.DedupWindow.Hours() != 6 || p.LedgerEnabled() {
		t.Fatalf("overrides: %+v %v", p, err)
	}
	for name, env := range map[string]map[string]string{
		"per sweep zero":  {EnvMaxPerSweep: "0"},
		"per sweep large": {EnvMaxPerSweep: "500"},
		"ledger":          {EnvLedger: "postgres"},
		"window":          {EnvDedupWindow: "yesterday"},
		"sweep duration":  {EnvMaxSweepDuration: "-1h"},
	} {
		if _, err := Load(envFrom(env)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestTurnLimitUsesSweepMarker(t *testing.T) {
	t.Parallel()
	p := Policy{MaxTurnDuration: 20 * time.Minute, MaxSweepDuration: time.Hour}
	if got := p.TurnLimit("Investigate Causely issue 123."); got != 20*time.Minute {
		t.Fatalf("single issue limit %s", got)
	}
	if got := p.TurnLimit("\n  [causely-sweep]\nSweep active issues."); got != time.Hour {
		t.Fatalf("sweep limit %s", got)
	}
	if got := p.TurnLimit("Please do not treat [causely-sweep] in the middle as a sweep"); got != 20*time.Minute {
		t.Fatalf("marker must lead the prompt, got %s", got)
	}
}

func TestDenyPatternsLedger(t *testing.T) {
	t.Parallel()
	ledger := Policy{ActionMode: ActionModeObserve, GitHubRepo: "acme/shop", Ledger: LedgerGitHubIssue}
	noLedger := Policy{ActionMode: ActionModeObserve, GitHubRepo: "acme/shop", Ledger: LedgerOff}
	act := Policy{ActionMode: ActionModeAct, GitHubRepo: "acme/shop", Ledger: LedgerGitHubIssue}
	lookup := `gh api "repos/acme/shop/issues?labels=causely-investigation&state=all&sort=updated&direction=desc&per_page=100" --jq '.[] | {number}'`
	create := "gh issue create --repo acme/shop --label causely-investigation --title 'Causely issue 42: x' --body-file /tmp/ledger.md"
	comment := "gh issue comment 7 --repo acme/shop --body-file /tmp/outcome.md"
	label := "gh label create causely-investigation --repo acme/shop --color 5319e7 --description 'Causely investigator ledger' 2>/dev/null || true"
	cases := []struct {
		command string
		policy  Policy
		deny    bool
	}{
		{lookup, ledger, false},
		{lookup, noLedger, false},
		{create, ledger, false},
		{comment, ledger, false},
		{label, ledger, false},
		{create, noLedger, true},
		{comment, noLedger, true},
		{label, noLedger, true},
		{create, act, false},
		{"gh issue close 7 --repo acme/shop", ledger, true},
		{"gh issue edit 7 --repo acme/shop --title x", ledger, true},
		{"gh issue delete 7 --repo acme/shop --yes", act, true},
		{"gh label delete causely-investigation --repo acme/shop --yes", act, true},
		// The ledger does not reopen PR writes in observe mode.
		{"gh pr create --title fix --body x", ledger, true},
		{"git push -u origin causely/42-fix", ledger, true},
	}
	for _, tc := range cases {
		if got := denied(tc.policy, tc.command); got != tc.deny {
			t.Errorf("mode=%s ledger=%s %q: denied=%v, want %v", tc.policy.ActionMode, tc.policy.Ledger, tc.command, got, tc.deny)
		}
	}
}
