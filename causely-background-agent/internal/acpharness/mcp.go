package acpharness

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
)

// kagentEnvPlaceholder is how kagent's adkconfig builder encodes a
// Secret-backed MCP header: the literal value is replaced by
// __KAGENT_ENV[NAME]__ and NAME is injected into the Actor environment.
// Under Substrate that variable holds only a placeholder the egress gateway
// replaces; a standalone run may pass the real value.
var kagentEnvPlaceholder = regexp.MustCompile(`__KAGENT_ENV\[([A-Za-z_][A-Za-z0-9_]*)\]__`)

// HeaderSecretNames lists the environment variables kagent injected for
// Secret-backed MCP headers.
func HeaderSecretNames(agent *configv1.ADKAgentConfig) []string {
	var names []string
	collect := func(headers map[string]string) {
		for _, v := range headers {
			for _, m := range kagentEnvPlaceholder.FindAllStringSubmatch(v, -1) {
				names = append(names, m[1])
			}
		}
	}
	for _, t := range agent.GetHttpTools() {
		collect(t.GetParams().GetHeaders())
	}
	for _, t := range agent.GetSseTools() {
		collect(t.GetParams().GetHeaders())
	}
	return names
}

// TranslateHeaders rewrites each __KAGENT_ENV[NAME]__ in header values with
// reference(NAME), the agent's own syntax for reading an environment
// variable at connect time (Hermes "${NAME}", OpenCode "{env:NAME}"), so the
// credential never lands in a configuration file.
func TranslateHeaders(headers map[string]string, reference func(name string) string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		out[k] = kagentEnvPlaceholder.ReplaceAllStringFunc(v, func(m string) string {
			return reference(kagentEnvPlaceholder.FindStringSubmatch(m)[1])
		})
	}
	return out
}

var nonIdentifier = regexp.MustCompile(`[^a-z0-9]+`)

// MCPServerName derives a stable, readable server name from an MCP URL.
// kagent's AgentConfig does not carry the RemoteMCPServer's name, and agents
// prefix every MCP tool with it, so https://api.causely.app/mcp becomes
// "causely" and an in-cluster http://causely-mcp.causely.svc:8080/mcp
// becomes "causely_mcp". taken reports names already in use.
func MCPServerName(rawURL string, taken func(string) bool) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return "", fmt.Errorf("MCP server URL %q must be an absolute http(s) URL", rawURL)
	}
	labels := strings.Split(strings.ToLower(parsed.Hostname()), ".")
	base := labels[0]
	for _, label := range labels {
		if label == "api" || label == "mcp" || label == "www" {
			continue
		}
		base = label
		break
	}
	base = strings.Trim(nonIdentifier.ReplaceAllString(base, "_"), "_")
	if base == "" || (base[0] >= '0' && base[0] <= '9') {
		base = "mcp_" + base
	}
	name := base
	for i := 2; ; i++ {
		if !taken(name) {
			return name, nil
		}
		name = fmt.Sprintf("%s_%d", base, i)
	}
}
