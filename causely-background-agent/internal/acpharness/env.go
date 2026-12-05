package acpharness

import (
	"fmt"
	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ghTokenFile is the file written under the secrets directory that the gh
// wrapper in the image (gh-wrapper.sh) reads.
const ghTokenFile = "gh-token"

// RuntimeEnv records which credentials the Actor was started with. Only
// presence is recorded; values never leave the process environment.
type RuntimeEnv struct {
	AnthropicKey bool
	OpenAIKey    bool
	GitHubToken  bool
}

// PrepareProcessEnvironment builds the agent process environment from the
// harness's own, keeping credentials out of what the agent passes to the
// commands the model runs:
//
//   - GH_TOKEN is written to secretsDir/gh-token and removed. The image's gh
//     wrapper reads the file instead (git uses gh as credential helper), so
//     the token is not in any command's environment. Hermes would refuse to
//     pass GH_TOKEN to subprocesses anyway.
//   - Each kagent MCP header credential (headerSecrets) is renamed to
//     secretEnvName(name) (Hermes: a name it strips from every subprocess).
//     Under Substrate these hold only the egress placeholder, but a
//     standalone run may pass real values.
//   - kagent's own variables (KAGENT_TOKEN, the bootstrap descriptor and
//     the configuration) are removed.
//   - The investigator has no cluster access, so KUBECONFIG (and the former
//     KUBECONFIG_DATA) never reach the agent either.
//
// secretsDir must be outside /data, which Substrate snapshots.
func PrepareProcessEnvironment(environ []string, secretsDir string, headerSecrets []string, secretEnvName func(string) string) ([]string, RuntimeEnv, error) {
	values := map[string]string{}
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		values[name] = value
	}
	present := func(name string) bool { return strings.TrimSpace(values[name]) != "" }
	env := RuntimeEnv{
		AnthropicKey: present("ANTHROPIC_API_KEY"),
		OpenAIKey:    present("OPENAI_API_KEY"),
	}

	// KAGENT_TOKEN authenticates the Actor to the kagent control plane and
	// KAGENT_BOOTSTRAP_JSON locates its configuration; only the adapter uses
	// them, so the commands the model runs never see them.
	drop := append([]string{policy.EnvGitHubToken, "KUBECONFIG", "KAGENT_TOKEN", "KAGENT_BOOTSTRAP_JSON", ConfigEnv, AgentCardEnv}, policy.RemovedEnv()...)
	var add []string

	if present(policy.EnvGitHubToken) {
		if err := os.MkdirAll(secretsDir, 0o700); err != nil {
			return nil, RuntimeEnv{}, fmt.Errorf("create secrets directory: %w", err)
		}
		path := filepath.Join(secretsDir, ghTokenFile)
		if err := os.WriteFile(path, []byte(strings.TrimSpace(values[policy.EnvGitHubToken])), 0o600); err != nil {
			return nil, RuntimeEnv{}, fmt.Errorf("write %s: %w", ghTokenFile, err)
		}
		env.GitHubToken = true
	}
	for _, name := range headerSecrets {
		value, ok := values[name]
		if !ok {
			return nil, RuntimeEnv{}, fmt.Errorf("MCP header credential %s is referenced by the kagent configuration but not set", name)
		}
		if renamed := secretEnvName(name); renamed != name {
			drop = append(drop, name)
			add = append(add, renamed+"="+value)
		}
	}

	out := make([]string, 0, len(environ)+len(add))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(drop, name) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, add...), env, nil
}

// FileExists reports whether path exists.
func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
