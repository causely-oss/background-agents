package kagent_test

import (
	"bufio"
	"bytes"
	"flag"
	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite deploy/kagent/<variant>/deployment-policy.md from policy.env")

// builtinVariants are the deploy/kagent overlays that run on one of kagent's
// built-in harnesses. No code from this repository runs there, so their
// deployment policy cannot be appended at startup the way the Hermes adapter
// does; it is rendered here, by the same code, into a file the AgentTemplate
// includes.
var builtinVariants = []string{"claude", "codex", "adk"}

// TestBuiltinDeploymentPolicies renders each built-in variant's policy.env
// with policy.DeploymentPolicy and compares it with the checked-in
// deployment-policy.md. Run with -update after changing policy.env or the
// renderer.
func TestBuiltinDeploymentPolicies(t *testing.T) {
	for _, variant := range builtinVariants {
		t.Run(variant, func(t *testing.T) {
			dir := variant
			env := readEnvFile(t, filepath.Join(dir, "policy.env"))
			pol, err := policy.Load(func(name string) string { return env[name] })
			if err != nil {
				t.Fatalf("policy.env: %v", err)
			}
			// What the built-in images can honour: no gh means no PRs and no
			// ledger, and nothing but the credentials enforces the policy.
			if pol.Acting() {
				t.Fatalf("policy.env: %s=act is not supported on a built-in harness (no gh, no deny rules)", policy.EnvActionMode)
			}
			if pol.Ledger != policy.LedgerOff {
				t.Fatalf("policy.env: set %s=off; the ledger needs gh, which the built-in images lack", policy.EnvLedger)
			}
			for _, name := range []string{"CAUSELY_ALLOW_KUBE_MUTATIONS", "CAUSELY_KUBE_API_SERVER", "KUBECONFIG_DATA", policy.EnvGitHubToken} {
				if _, ok := env[name]; ok {
					t.Fatalf("policy.env: %s has no effect on a built-in harness", name)
				}
			}
			got := policy.DeploymentPolicy(pol, policy.RuntimeCaps{GitHubToken: pol.GitHubRepo != ""})
			path := filepath.Join(dir, "deployment-policy.md")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run go test ./deploy/kagent -run TestBuiltinDeploymentPolicies -update)", err)
			}
			if string(want) != got {
				t.Fatalf("%s is stale; run go test ./deploy/kagent -run TestBuiltinDeploymentPolicies -update\n--- rendered:\n%s", path, got)
			}
		})
	}
}

// readEnvFile reads NAME=value lines, skipping blanks and # comments.
func readEnvFile(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("%s: %q is not NAME=value", path, line)
		}
		env[strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	return env
}
