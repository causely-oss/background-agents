package kagent_test

import (
	"bytes"
	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	apiv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/api/v1"
	"github.com/kagent-dev/kagent/go/api/scheduledrun"
	"github.com/kagent-dev/kagent/go/api/v1alpha3"
	"google.golang.org/protobuf/encoding/protojson"
	"sigs.k8s.io/yaml"
)

// kagentObjects holds the kagent resources of one directory under
// deploy/kagent, decoded strictly into kagent's own v1alpha3 types.
type kagentObjects struct {
	harnesses      []*v1alpha3.Harness
	templates      []*v1alpha3.AgentTemplate
	agents         []*v1alpha3.Agent
	modelConfigs   []*v1alpha3.ModelConfig
	mcpServers     []*v1alpha3.RemoteMCPServer
	egressPolicies []*v1alpha3.EgressPolicy
}

// loadKagentDir decodes every kagent resource in the directory's YAML files
// (kustomization.yaml aside), rejecting unknown fields, so a misspelled
// field fails here rather than being dropped by the API server's pruning.
func loadKagentDir(t *testing.T, dir string) kagentObjects {
	t.Helper()
	var out kagentObjects
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if filepath.Base(file) == "kustomization.yaml" {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, doc := range bytes.Split(raw, []byte("\n---\n")) {
			var meta struct {
				APIVersion string `json:"apiVersion"`
				Kind       string `json:"kind"`
			}
			if err := yaml.Unmarshal(doc, &meta); err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			if !strings.HasPrefix(meta.APIVersion, "api.kagent.dev/") {
				continue
			}
			if meta.APIVersion != v1alpha3.GroupVersion.String() {
				t.Fatalf("%s %s: apiVersion %q", file, meta.Kind, meta.APIVersion)
			}
			var target any
			switch meta.Kind {
			case "Harness":
				obj := &v1alpha3.Harness{}
				out.harnesses, target = append(out.harnesses, obj), obj
			case "AgentTemplate":
				obj := &v1alpha3.AgentTemplate{}
				out.templates, target = append(out.templates, obj), obj
			case "Agent":
				obj := &v1alpha3.Agent{}
				out.agents, target = append(out.agents, obj), obj
			case "ModelConfig":
				obj := &v1alpha3.ModelConfig{}
				out.modelConfigs, target = append(out.modelConfigs, obj), obj
			case "RemoteMCPServer":
				obj := &v1alpha3.RemoteMCPServer{}
				out.mcpServers, target = append(out.mcpServers, obj), obj
			case "EgressPolicy":
				obj := &v1alpha3.EgressPolicy{}
				out.egressPolicies, target = append(out.egressPolicies, obj), obj
			default:
				t.Fatalf("%s: unexpected kagent kind %s", file, meta.Kind)
			}
			if err := yaml.UnmarshalStrict(doc, target); err != nil {
				t.Fatalf("%s %s: %v", file, meta.Kind, err)
			}
		}
	}
	return out
}

// kustomization is the part of a kustomization.yaml these tests check.
type kustomization struct {
	Namespace          string   `json:"namespace"`
	Resources          []string `json:"resources"`
	ConfigMapGenerator []struct {
		Name  string   `json:"name"`
		Files []string `json:"files"`
	} `json:"configMapGenerator"`
	GeneratorOptions struct {
		DisableNameSuffixHash bool `json:"disableNameSuffixHash"`
	} `json:"generatorOptions"`
}

func loadKustomization(t *testing.T, dir string) kustomization {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "kustomization.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var k kustomization
	if err := yaml.Unmarshal(raw, &k); err != nil {
		t.Fatalf("%s/kustomization.yaml: %v", dir, err)
	}
	if k.Namespace != "kagent" {
		t.Fatalf("%s/kustomization.yaml: namespace %q, want kagent", dir, k.Namespace)
	}
	for _, generator := range k.ConfigMapGenerator {
		for _, file := range generator.Files {
			if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
				t.Fatalf("%s: ConfigMap %s: %v", dir, generator.Name, err)
			}
		}
	}
	// AgentTemplates name these ConfigMaps in promptTemplate.dataSources and
	// systemPromptFrom, which kustomize does not rewrite to hashed names.
	if len(k.ConfigMapGenerator) > 0 && !k.GeneratorOptions.DisableNameSuffixHash {
		t.Fatalf("%s/kustomization.yaml: set generatorOptions.disableNameSuffixHash", dir)
	}
	return k
}

func (k kustomization) generates(name string) bool {
	for _, generator := range k.ConfigMapGenerator {
		if generator.Name == name {
			return true
		}
	}
	return false
}

// causelyWriteTool reports whether a Causely MCP tool name changes state.
func causelyWriteTool(name string) bool {
	return strings.Contains(name, "ignore") || strings.HasPrefix(name, "set_") || strings.HasPrefix(name, "clear_") ||
		strings.HasPrefix(name, "create_") || strings.HasPrefix(name, "update_") || strings.HasPrefix(name, "delete_") ||
		name == "submit_feedback"
}

const promptConfigMap = "causely-investigator-prompt"

// TestKagentBase checks the shared resources every variant includes.
func TestKagentBase(t *testing.T) {
	t.Parallel()
	dir := "base"
	k := loadKustomization(t, dir)
	if !k.generates(promptConfigMap) {
		t.Fatalf("base must generate the %s ConfigMap", promptConfigMap)
	}
	objs := loadKagentDir(t, dir)
	if len(objs.harnesses)+len(objs.templates)+len(objs.agents) != 0 {
		t.Fatal("base must not carry a Harness, AgentTemplate or Agent; those are per variant")
	}
	if len(objs.mcpServers) != 1 || objs.mcpServers[0].Name != "causely" {
		t.Fatalf("base must define the causely RemoteMCPServer, got %d servers", len(objs.mcpServers))
	}
	if len(objs.egressPolicies) != 2 ||
		objs.egressPolicies[0].Name != "causely-github" || objs.egressPolicies[1].Name != "causely-otel" {
		t.Fatal("base must define the causely-github and causely-otel EgressPolicies")
	}
	if len(objs.modelConfigs) != 1 || objs.modelConfigs[0].Name != "causely-anthropic" {
		t.Fatal("base must define the causely-anthropic ModelConfig")
	}
}

// byoVariants are the overlays that run this repository's ACP harness as a
// BYO Harness, with the policy in Harness env.
var byoVariants = []struct {
	dir, harness, template, command string
}{
	// The hermes names are the ones scheduled-sweep.json, triggering.md and
	// the mediator URL examples use.
	{"hermes", "causely-hermes", "causely-investigator", "/usr/local/bin/causely-hermes"},
	{"opencode", "causely-opencode", "causely-investigator-opencode", "/usr/local/bin/causely-opencode"},
}

// TestKagentBYOVariants checks the BYO variants (hermes, opencode): the
// harness image and command, observe mode by default, the shared prompt,
// and the read-only Causely allowlist.
func TestKagentBYOVariants(t *testing.T) {
	t.Parallel()
	for _, v := range byoVariants {
		t.Run(v.dir, func(t *testing.T) {
			loadKustomization(t, v.dir)
			objs := loadKagentDir(t, v.dir)
			if len(objs.harnesses) != 1 || len(objs.templates) != 1 || len(objs.agents) != 1 {
				t.Fatalf("%s must define one Harness, AgentTemplate and Agent", v.dir)
			}
			harness, template, agent := objs.harnesses[0], objs.templates[0], objs.agents[0]

			if harness.Name != v.harness || harness.Namespace != "kagent" {
				t.Fatalf("Harness is %s/%s, want kagent/%s", harness.Namespace, harness.Name, v.harness)
			}
			if harness.Spec.BYO == nil || len(harness.Spec.Workload.Command) == 0 || harness.Spec.Workload.Command[0] != v.command {
				t.Fatalf("Harness must be BYO and run %s: %+v", v.command, harness.Spec)
			}
			if harness.Spec.Workload.Image == nil || !strings.Contains(*harness.Spec.Workload.Image, "@sha256:") {
				t.Fatalf("Harness image must be pinned by digest: %v", harness.Spec.Workload.Image)
			}
			env := map[string]string{}
			for _, e := range harness.Spec.Env {
				env[e.Name] = e.Value
			}
			if _, err := policy.Load(func(name string) string { return env[name] }); err != nil {
				t.Fatalf("Harness env is not a valid policy: %v", err)
			}
			if v := env[policy.EnvActionMode]; v != policy.ActionModeObserve {
				t.Fatalf("the shipped Harness must default to observe mode, got %q", v)
			}
			// No cluster access: nothing in the Harness env configures any
			// (policy.Load also rejects these variables at startup).
			for _, name := range []string{"CAUSELY_ALLOW_KUBE_MUTATIONS", "CAUSELY_KUBE_API_SERVER", "KUBECONFIG_DATA", "KUBECONFIG"} {
				if _, ok := env[name]; ok {
					t.Fatalf("%s: the investigator has no cluster access", name)
				}
			}
			// Harness env is literal; the GitHub token is injected at egress.
			if v := env[policy.EnvGitHubToken]; v != "egress-injected" {
				t.Fatalf("GH_TOKEN must be the egress placeholder, got %q", v)
			}

			if template.Name != v.template || template.Namespace != "kagent" {
				t.Fatalf("AgentTemplate is %s/%s, want kagent/%s", template.Namespace, template.Name, v.template)
			}
			if ref := template.Spec.SystemPromptFrom; ref == nil || ref.Name != promptConfigMap || ref.Key != "system-prompt.md" {
				t.Fatalf("%s must read the shared prompt from %s/system-prompt.md", v.dir, promptConfigMap)
			}
			checkReadOnlyAllowlist(t, template)

			if agent.Name != v.template || agent.Spec.HarnessRef.Name != harness.Name || agent.Spec.Template.Ref == nil ||
				agent.Spec.Template.Ref.Name != template.Name {
				t.Fatalf("Agent must bind %s to %s: %+v", v.template, v.harness, agent.Spec)
			}
			if !slices.ContainsFunc(agent.Spec.EgressPolicyRefs, func(r v1alpha3.EgressPolicyReference) bool { return r.Name == "causely-github" }) {
				t.Fatal("the Agent needs the causely-github EgressPolicy")
			}
		})
	}
}

var skillImagePattern = regexp.MustCompile(`^[^@\s]+/causely-investigator-skills@sha256:[0-9a-f]{64}$`)

// TestKagentBuiltinVariants checks the overlays that run on kagent's built-in
// Claude, Codex and ADK harnesses.
func TestKagentBuiltinVariants(t *testing.T) {
	t.Parallel()
	base := loadKagentDir(t, "base")
	for _, variant := range builtinVariants {
		t.Run(variant, func(t *testing.T) {
			dir := variant
			k := loadKustomization(t, dir)
			if !slices.Contains(k.Resources, "../base") {
				t.Fatalf("%s must include ../base", variant)
			}
			policyConfigMap := "causely-investigator-" + variant + "-policy"
			if !k.generates(policyConfigMap) {
				t.Fatalf("%s must generate the %s ConfigMap from deployment-policy.md", variant, policyConfigMap)
			}
			objs := loadKagentDir(t, dir)
			if len(objs.harnesses) != 1 || len(objs.templates) != 1 || len(objs.agents) != 1 {
				t.Fatalf("%s must define one Harness, AgentTemplate and Agent", variant)
			}
			harness, template, agent := objs.harnesses[0], objs.templates[0], objs.agents[0]

			if harness.Name != "causely-"+variant {
				t.Fatalf("Harness is %s, want causely-%s", harness.Name, variant)
			}
			spec := harness.Spec
			kind := map[string]bool{"claude": spec.Claude != nil, "codex": spec.Codex != nil, "adk": spec.Kagent != nil}
			if !kind[variant] || spec.BYO != nil || (spec.Claude != nil) && (spec.Codex != nil || spec.Kagent != nil) || (spec.Codex != nil && spec.Kagent != nil) {
				t.Fatalf("Harness causely-%s must select exactly the %s harness: %+v", variant, variant, spec)
			}
			// The built-in image comes from the installed kagent release;
			// pinning one here would drift from the controller.
			if spec.Workload.Image != nil || len(spec.Env) != 0 {
				t.Fatalf("Harness causely-%s must not set workload.image or env (policy is in policy.env)", variant)
			}

			name := "causely-investigator-" + variant
			if template.Name != name {
				t.Fatalf("AgentTemplate is %s, want %s", template.Name, name)
			}
			if template.Spec.SystemPromptFrom != nil {
				t.Fatal("built-in variants build their prompt from promptTemplate, not systemPromptFrom")
			}
			if template.Spec.PromptTemplate == nil {
				t.Fatal("promptTemplate is required to include the shared prompt and the policy")
			}
			sources := map[string]string{}
			for _, source := range template.Spec.PromptTemplate.DataSources {
				sources[source.Alias] = source.Name
			}
			if sources["prompt"] != promptConfigMap || sources["policy"] != policyConfigMap {
				t.Fatalf("promptTemplate.dataSources must be prompt=%s and policy=%s, got %v", promptConfigMap, policyConfigMap, sources)
			}
			prompt := template.Spec.SystemPrompt
			promptAt := strings.Index(prompt, `{{ include "prompt/system-prompt.md" }}`)
			policyAt := strings.Index(prompt, `{{ include "policy/deployment-policy.md" }}`)
			if promptAt < 0 || policyAt < promptAt {
				t.Fatalf("systemPrompt must include the shared prompt, then the deployment policy:\n%s", prompt)
			}

			if len(template.Spec.Skills) != 1 || template.Spec.Skills[0].Name != "causely-investigation" {
				t.Fatal("the causely-investigation skill must be bound")
			}
			// kagent materializes skills during the golden snapshot build,
			// whose egress reaches only the control plane: a git or S3 source
			// cannot be fetched there, an OCI one is mounted by Substrate.
			skill := template.Spec.Skills[0].Source
			if skill.Git != nil || skill.Bucket != nil || !skillImagePattern.MatchString(skill.OCI) {
				t.Fatalf("the skill must be the skills.Dockerfile image pinned by digest, got %+v", skill)
			}
			// skills.Dockerfile copies skills/ (two levels up) to /skills.
			if _, err := os.Stat(filepath.Join("..", "..", skill.Path, "SKILL.md")); err != nil {
				t.Fatalf("skill path %q is not in skills.Dockerfile's image: %v", skill.Path, err)
			}

			if len(template.Spec.Tools) != 1 || template.Spec.Tools[0].MCP == nil || template.Spec.Tools[0].MCP.Server.Name != "causely" {
				t.Fatal("the causely RemoteMCPServer must be the one tool binding")
			}
			if variant == "claude" {
				// Claude exposes the whole server whatever the list says; a list
				// here would only suggest a restriction that does not exist.
				if len(template.Spec.Tools[0].MCP.Tools) != 0 {
					t.Fatal("claude cannot select a subset of MCP tools; bind the whole server and rely on a Viewer-role Causely credential")
				}
			} else {
				checkReadOnlyAllowlist(t, template)
			}

			models := map[string]*v1alpha3.ModelConfig{}
			for _, m := range append(slices.Clone(base.modelConfigs), objs.modelConfigs...) {
				models[m.Name] = m
			}
			model := models[template.Spec.ModelConfig.Name]
			if model == nil {
				t.Fatalf("ModelConfig %q is not defined in base or %s", template.Spec.ModelConfig.Name, variant)
			}
			switch variant {
			case "claude":
				if model.Spec.Provider != v1alpha3.ModelProviderAnthropic {
					t.Fatalf("the Claude harness needs an Anthropic model, got %s", model.Spec.Provider)
				}
				// "Claude does not support Anthropic provider options beyond
				// baseUrl yet" (kagent 1.0.1 admission).
				if a := model.Spec.Anthropic; a != nil {
					rest := *a
					rest.BaseURL = ""
					if !reflect.DeepEqual(rest, v1alpha3.AnthropicConfig{}) {
						t.Fatalf("the Claude harness accepts no Anthropic options but baseUrl: %+v", *a)
					}
				}
			case "codex":
				if model.Spec.Provider != v1alpha3.ModelProviderOpenAI || model.Spec.OpenAI == nil || model.Spec.OpenAI.APIFormat == nil ||
					*model.Spec.OpenAI.APIFormat != v1alpha3.OpenAIAPIFormatResponses {
					t.Fatal("the Codex harness needs an OpenAI model with openAI.apiFormat: responses")
				}
			}

			if agent.Name != name || agent.Spec.HarnessRef.Name != harness.Name || agent.Spec.Template.Ref == nil || agent.Spec.Template.Ref.Name != template.Name {
				t.Fatalf("Agent must bind %s to %s: %+v", name, harness.Name, agent.Spec)
			}
			if !slices.ContainsFunc(agent.Spec.EgressPolicyRefs, func(r v1alpha3.EgressPolicyReference) bool { return r.Name == "causely-github" }) {
				t.Fatal("the Agent needs the causely-github EgressPolicy to clone the repository")
			}
		})
	}
}

func checkReadOnlyAllowlist(t *testing.T, template *v1alpha3.AgentTemplate) {
	t.Helper()
	for _, tool := range template.Spec.Tools {
		if tool.MCP == nil || tool.MCP.Server.Name != "causely" {
			continue
		}
		if len(tool.MCP.Tools) == 0 {
			t.Fatalf("%s: the Causely binding needs a read-only tools allowlist", template.Name)
		}
		for _, name := range tool.MCP.Tools {
			if causelyWriteTool(name) {
				t.Fatalf("%s: write tool %q in the Causely allowlist", template.Name, name)
			}
		}
	}
}

// TestScheduledSweepRequest validates deploy/kagent/scheduled-sweep.json the
// way kagent's ScheduledRunService does: strict protojson into
// CreateScheduledRunRequest, then kagent's own schedule normalization and
// next-occurrence check. It also keeps the request consistent with the
// Agent it targets and with the adapter's sweep marker.
func TestScheduledSweepRequest(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("scheduled-sweep.json")
	if err != nil {
		t.Fatal(err)
	}
	var request apiv1.CreateScheduledRunRequest
	if err := protojson.Unmarshal(raw, &request); err != nil {
		t.Fatalf("scheduled-sweep.json: %v", err)
	}
	config := scheduledrun.Normalize(request.GetConfig())
	if _, err := scheduledrun.Next(config, time.Now()); err != nil {
		t.Fatalf("schedule rejected by kagent: %v", err)
	}
	if request.GetAgent().GetName() != "causely-investigator" || request.GetAgent().GetNamespace() != "kagent" {
		t.Fatalf("ScheduledRun targets %v, not the shipped hermes Agent", request.GetAgent())
	}
	if !policy.IsSweepPrompt(config.GetPrompt()) {
		t.Fatalf("sweep prompt must start with %q", policy.SweepMarker)
	}
	// kagent cancels the execution at its deadline; the adapter's own sweep
	// limit should fire first so Hermes is cancelled cleanly.
	if got := config.GetExecutionTimeout().AsDuration(); got <= policy.DefaultMaxSweepDuration {
		t.Fatalf("executionTimeout %s should exceed the default sweep limit %s", got, policy.DefaultMaxSweepDuration)
	}
}
