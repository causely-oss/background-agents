# Secrets

Create these in the `kagent` namespace (where the Harnesses, AgentTemplates,
Agents, ModelConfigs, RemoteMCPServer and EgressPolicy live) before applying
a variant. Never commit their values. Every variant uses the Causely and
GitHub Secrets; the model Secret depends on the variant.

| Secret | Key | Used by | Variants | Reaches |
|---|---|---|---|---|
| `causely-investigator-anthropic` | `api-key` | ModelConfigs `causely-anthropic`, `causely-anthropic-claude` | hermes, opencode, claude, adk | the Anthropic API, added by the egress gateway |
| `causely-investigator-openai` | `api-key` | ModelConfig `causely-openai-codex` | codex | the OpenAI API, added by the egress gateway |
| `causely-investigator-causely-mcp` | `authorization` | RemoteMCPServer `causely` header | all | the Causely MCP server, added by the egress gateway |
| `causely-investigator-github` | `api-token` | EgressPolicy `causely-github` | all | `api.github.com`, as `Authorization: Bearer <token>` |
| `causely-investigator-github` | `git-basic` | EgressPolicy `causely-github` | all | `github.com` (git over HTTPS), as `Authorization: Basic <value>` |

```bash
kubectl -n kagent create secret generic causely-investigator-anthropic \
  --from-literal=api-key="$ANTHROPIC_API_KEY"          # hermes, opencode, claude, adk

kubectl -n kagent create secret generic causely-investigator-openai \
  --from-literal=api-key="$OPENAI_API_KEY"             # codex

kubectl -n kagent create secret generic causely-investigator-causely-mcp \
  --from-literal=authorization="Bearer $CAUSELY_MCP_TOKEN"

kubectl -n kagent create secret generic causely-investigator-github \
  --from-literal=api-token="$GITHUB_TOKEN" \
  --from-literal=git-basic="$(printf 'x-access-token:%s' "$GITHUB_TOKEN" | base64)"
```

## How each credential is kept away from the model

With kagent 1.0 and Agent Substrate 1.0 no credential enters the Actor.
Substrate's egress gateway terminates TLS for the Actor's outgoing requests
(the Actor trusts it through `SSL_CERT_FILE`, `SSL_CERT_DIR` and
`GIT_SSL_CAINFO`, which Substrate sets) and replaces a credential header on
requests to the origins it is bound to:

- **Model key**: the Actor's `ANTHROPIC_API_KEY` / `OPENAI_API_KEY` is a
  placeholder (`kagent-credential-injected`). Hermes (or Claude Code, Codex,
  the ADK engine) sends it; the gateway swaps in the ModelConfig's key on the
  way to the provider.
- **Causely MCP header**: kagent passes the header as
  `__KAGENT_ENV[KAGENT_CREDENTIAL_<hash>]__` and the variable holds a
  placeholder. On the hermes variant the adapter still renames it to
  `AUXILIARY_KAGENT_CREDENTIAL_<hash>_API_KEY` (a name Hermes strips from all
  subprocesses) and writes the header as `${...}`, so a standalone run with a
  real value keeps it out of commands too.
- **GitHub token**: on the hermes variant the Harness sets
  `GH_TOKEN=egress-injected`. The adapter
  writes it to `/tmp/causely-secrets/gh-token` for the `/usr/local/bin/gh`
  wrapper, git authenticates through `gh auth git-credential`, and both send
  the placeholder; the `causely-github` EgressPolicy replaces it.

The model can print its whole environment and learn only placeholders. What
it can do with the credentials through the gateway is still bounded only by
their scope:

- **GitHub**: a fine-grained personal access token or GitHub App token for the
  single repository in `CAUSELY_GITHUB_REPO`. Observe mode: Contents read,
  Metadata read, and Issues write for the investigation ledger (drop it if you
  set `CAUSELY_LEDGER=off`). Act mode: add Contents write and Pull requests
  write. Protect the default branch so a pushed branch can only become a PR.
  An observe-mode token without Contents or Pull requests write cannot push or
  open a PR however the model behaves; the worst it can do is file issues.
- **Causely**: a token for the tenant this deployment investigates, for a
  user with the **Viewer** role. Causely's write tools (`ignore_issue`,
  `set_service_tier`, threshold configurations, snapshots, ...) require
  Developer or Admin, so a Viewer token makes them fail server-side. The
  hermes, codex and adk AgentTemplates also hide them with a tool allowlist;
  the claude variant cannot (Claude binds an MCP server's tools all or
  nothing), so there the Viewer role is the only thing stopping them.
- **Kubernetes**: none. The investigator has no cluster access: no
  kubectl in the images, no kubeconfig, no ServiceAccount or RBAC, and no
  EgressPolicy to an API server. Live state comes from Causely's tools
  (config, events, logs, metrics, health, topology). This is deliberate: a
  background agent should not hold credentials for one cluster, let alone
  several, and the investigations that need a cluster command end as a
  recommendation for a human to run.
