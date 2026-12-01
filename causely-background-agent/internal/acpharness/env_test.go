package acpharness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// auxiliaryName renames like the Hermes backend does.
func auxiliaryName(name string) string { return "AUXILIARY_" + name + "_API_KEY" }

func readSecret(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("%s mode %v, want 0600", path, info.Mode())
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}

func TestPrepareProcessEnvironmentMovesCredentialsOutOfEnv(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "secrets")
	environ := []string{
		"PATH=/bin",
		"KUBECONFIG=/old",
		"KUBECONFIG_DATA=apiVersion: v1\nkind: Config\n",
		"CAUSELY_KUBE_API_SERVER=https://kubernetes.default.svc",
		"GH_TOKEN=github_pat_x\n",
		"ANTHROPIC_API_KEY=sk",
		"KAGENT_CREDENTIAL_ABC=Bearer causely",
		"KAGENT_TOKEN=actor-jwt",
		`KAGENT_BOOTSTRAP_JSON={"format_version":1}`,
	}
	out, env, err := PrepareProcessEnvironment(environ, dir, []string{"KAGENT_CREDENTIAL_ABC"}, auxiliaryName)
	if err != nil {
		t.Fatal(err)
	}
	if !env.GitHubToken || !env.AnthropicKey || env.OpenAIKey {
		t.Fatalf("RuntimeEnv: %+v", env)
	}
	for _, kv := range out {
		for _, gone := range []string{"KUBECONFIG_DATA=", "KUBECONFIG=", "CAUSELY_KUBE_API_SERVER=", "GH_TOKEN=", "KAGENT_CREDENTIAL_ABC=", "KAGENT_TOKEN=", "KAGENT_BOOTSTRAP_JSON="} {
			if strings.HasPrefix(kv, gone) {
				t.Fatalf("%q must not reach the agent: %v", kv, out)
			}
		}
	}
	for _, want := range []string{
		"AUXILIARY_KAGENT_CREDENTIAL_ABC_API_KEY=Bearer causely",
		"ANTHROPIC_API_KEY=sk", // the agent needs it; under Substrate it is a placeholder
		"PATH=/bin",
	} {
		if !slices.Contains(out, want) {
			t.Fatalf("missing %q in %v", want, out)
		}
	}
	// No cluster access: no kubeconfig file is written either.
	if FileExists(filepath.Join(dir, "kubeconfig")) {
		t.Fatal("a kubeconfig must never be written")
	}
	if got := readSecret(t, filepath.Join(dir, ghTokenFile)); got != "github_pat_x" {
		t.Fatalf("gh token %q", got)
	}
}

func TestPrepareProcessEnvironmentMissingHeaderCredential(t *testing.T) {
	t.Parallel()
	_, _, err := PrepareProcessEnvironment([]string{"PATH=/bin"}, t.TempDir(), []string{"KAGENT_CREDENTIAL_NOPE"}, auxiliaryName)
	if err == nil || !strings.Contains(err.Error(), "KAGENT_CREDENTIAL_NOPE") {
		t.Fatalf("expected missing credential error, got %v", err)
	}
}

func TestPrepareProcessEnvironmentNoCredentials(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "secrets")
	_, env, err := PrepareProcessEnvironment([]string{"PATH=/bin", "GH_TOKEN="}, dir, nil, auxiliaryName)
	if err != nil || env.GitHubToken {
		t.Fatalf("expected no credentials, got %+v %v", env, err)
	}
	if FileExists(dir) {
		t.Fatal("no secrets directory should be created when there are no secrets")
	}
}

// A backend that keeps credential names (OpenCode) gets them unchanged.
func TestPrepareProcessEnvironmentKeepsHeaderCredentialName(t *testing.T) {
	t.Parallel()
	out, _, err := PrepareProcessEnvironment([]string{"KAGENT_CREDENTIAL_ABC=egress-injected"}, t.TempDir(), []string{"KAGENT_CREDENTIAL_ABC"}, func(n string) string { return n })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out, []string{"KAGENT_CREDENTIAL_ABC=egress-injected"}) {
		t.Fatalf("out = %v", out)
	}
}
