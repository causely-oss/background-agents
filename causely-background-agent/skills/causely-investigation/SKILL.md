---
name: causely-investigation
description: Command recipes and the required report format for investigating Causely issues (one pushed issue, or a scheduled sweep) with Causely MCP and, where the deployment has them, a GitHub-issue ledger, git and gh, ending in a fix PR, an immediate remediation, or no action needed.
---

# Investigating Causely issues

Use this together with the system prompt, which sets the method (verify
before concluding, do not adopt Causely's remediation hint, prefer immediate
remediation over code) and the order of the per-issue pre-checks. This skill
covers the mechanics and the report. The "Deployment policy" section of your
system prompt says what this deployment allows: observe vs act, the
repository, the ledger, scope, and the sweep size. Commands that
policy forbids may be blocked by the harness or refused by a credential; do
not try to work around either. Note it in your report and carry on.

Not every runtime has every tool. Use the sections the deployment policy
enables (a ledger, `gh`) and skip the rest. Causely's tools are
named below without a prefix; your runtime may show them as
`mcp__causely__get_issue_details` or similar.

Below, `REPO` is the repository from the deployment policy and `ID` is the
Causely issue ID.

Order of operations for one issue (the system prompt's "Per-issue
procedure" has the same order). The cheap checks come first so a duplicate or
stale issue costs almost nothing:

1. Scope check, from the notification if it has the namespace (section 1,
   last paragraph).
2. Ledger lookup (section 0, "Look up").
3. `get_issue_details` and its `state` check (section 1). Then the
   same-origin check against the ledger list you already fetched (section 0).
4. Claim the issue in the ledger (section 0).
5. Investigate (sections 1 to 3), then finish (section 4) and record the
   outcome (section 0).

## 0. Ledger (when the deployment policy has one)

The ledger is one GitHub issue per Causely issue in `REPO`, labeled
`causely-investigation`, whose body contains the line `causely-issue: ID`.
Comments on it record each claim and each outcome. It is how separate,
short-lived runs (mediator pushes, sweeps, people) avoid investigating the
same issue twice.

**Look up.** Use the REST list endpoint, not search (search lags new
issues by up to a minute). One call returns the recent ledger, so a sweep can
check every candidate at once:

```bash
gh api "repos/REPO/issues?labels=causely-investigation&state=all&sort=updated&direction=desc&per_page=100" \
  --jq '.[] | {number, state, updated_at, html_url, id_line: (.body | capture("causely-issue: (?<id>\\S+)").id), root: ((.body | capture("root-entity: (?<r>\\S+)")? // {}) | .r), diagnosis: ((.body | capture("diagnosis: (?<d>.+)")? // {}) | .d)}'
gh pr list --repo REPO --state open --json number,url,headRefName,body \
  --jq '.[] | select(.headRefName | startswith("causely/")) | {number, url, headRefName}'
```

Skip the issue as `already_handled` when its ledger entry's `updated_at` is
within the dedup window, or when an open PR's branch starts with
`causely/ID` or its body contains `causely-issue: ID`. A message containing
the word `force` overrides this. Do not comment when you skip.

**Same origin.** The ledger keys on the issue ID, but Causely can raise
several issues for one incident. Once `get_issue_details` has returned
(section 1), compare its `root_entity_id` and primary diagnosis name with the
`root` and `diagnosis` fields of the list above (`root` and `diagnosis` are
null on entries written before these lines existed, so they never match).
When an entry other than this issue's own has the same `root` and the same
`diagnosis` and its `updated_at` is within the dedup window, skip this issue
as `already_handled` and cite that ledger entry as covering it ("same root
entity and diagnosis"). Do not comment on it. `force` overrides this too.

**Claim** before the deep investigation (right after the "still active"
check and the same-origin check), so a parallel run sees it:

```bash
gh label create causely-investigation --repo REPO --color 5319e7 \
  --description "Causely investigator ledger" 2>/dev/null || true
# only if no ledger issue exists yet:
printf 'causely-issue: %s\nroot-entity: %s\ndiagnosis: %s\n\nEntity: %s\nCausely: %s\n' "ID" "<root_entity_id>" "<primary diagnosis name>" "<entity> (<namespace>)" "<link>" > /tmp/ledger.md
gh issue create --repo REPO --label causely-investigation \
  --title "Causely issue ID: <issue name>" --body-file /tmp/ledger.md
gh issue comment <number> --repo REPO \
  --body "claimed $(date -u +%Y-%m-%dT%H:%M:%SZ) by <single-issue|sweep> run, mode <observe|act>"
```

**Record** the outcome when you finish the issue: comment the issue's
OUTCOME block (and, for `fix_pr`, the PR URL) with
`gh issue comment <number> --repo REPO --body-file /tmp/outcome.md`. Never
close, edit or delete ledger issues; people do that.

## 1. Read the issue from Causely

Start from the issue ID in the request. Work issues-first: an **issue** is
the stable incident identity and a **diagnosis** is Causely's current best
explanation of it, which changes as signals change.

- `get_issue_details(issue_id=)`: one call returns the causal chain
  (`entity_causal_chain`), the blast radius (`impact_service_graph`) and all
  diagnoses. Check its `state` first: if the issue is no longer active, or
  Causely reports it as not found, stop with `no_action_needed` ("resolved
  before investigation"). Pass the issue's own top-level `id`;
  `primary_diagnosis.id` is a diagnosis ID and only works with the
  diagnosis tools.
- `entity_causal_chain` is why Causely reached the diagnosis: start at
  `root_entity_id` and follow the edges outward. Each node lists the signals
  the diagnosis causes there, with a probability that falls with distance
  from the root. The probabilities come from Causely's pre-built causal
  model, not from an LLM. `impact_service_graph` already holds the
  propagation path and the affected services; read it before calling
  `get_topology`.
- `description` is pre-synthesised evidence. Call `get_logs(diagnosis_id=)`
  only when the description is generic and the diagnosis has
  `has_stored_logs=true`.
- `get_entity_health(entity_id=<root_entity_id>, lookback_hours=<hours since
  started_at, rounded up, min 1>)`: the root entity's own state. Read
  `status`, `current_status.active_symptoms` and `related_symptoms`, `slos`,
  and for a Service `service_details` (upstream and downstream dependencies
  with their entity IDs, slow queries, `configuration_changes`). A section
  that could not be fetched is null and named in `unavailable`: say in the
  report that the Causely read was partial and which section was missing. Its
  `events` and `logs` cover only a short recent window, so treat them as
  hints and use `get_events` and `get_logs` for the incident window.
- `get_incident_impact(diagnosis_id=)`: the responsible team and the
  impacted customers and products, for the report.
- `get_diagnoses` only to filter (by symptom, name or entity type) or to
  drill into a non-primary diagnosis, with `get_diagnosis_details`.
- When the description is vague or the diagnosis looks wrong, check it
  against the model: `get_potential_diagnoses(entity_id=)` (every hypothesis
  for the entity, active and causality-only) and
  `get_signal_potential_diagnoses(entity_id=, signal_name=)` (which
  diagnoses could explain a signal). They are not `get_diagnoses` and
  `get_symptoms`, which return what was observed. Report a candidate with no
  active signals as "no supporting signals", never as "ruled out".
- Every entity you need already has an ID in the issue's data
  (`root_entity_id`, `entity_causal_chain`, `impact_service_graph`) or in
  `service_details`. Use those IDs directly; do not call `name_lookup` to find
  an entity. Use `name_lookup` only to get an exact signal or symptom name
  for `get_symptoms(symptom_name=)`, from its results, not from display text.

Your runtime may show these tools with a prefix (`mcp__causely__…`,
`causely_…`) or load them on demand through its tool search; ask it for them
by name.

If a scope is configured and the entity's namespace is outside it, stop and
report `out_of_scope`.

## 2. Check the cluster's state through Causely

Live state comes from Causely (and any other MCP server you were given), so it
is what Causely last observed, not proof of what is deployed right now.

| Question | Use |
|---|---|
| Pod, node or container health | `get_entity_health(entity_id=)`, with the ID from the causal chain or `service_details` |
| Why did a pod restart: OOMKill, CrashLoopBackOff, eviction | `get_events(entity_id=, severity_filter=WARNING)` |
| Resource limits, HPA and other config | `get_config(entity_id=, name_contains=)` |
| CPU, memory, network, latency, error rate | `get_metrics(entity_ids=, metrics=)` |
| Running logs of an entity | `get_logs(entity_id=, severity_filter=, message_contains=)` |
| Namespace sweep | `get_environment_health(namespaces=)` |
| What changed: a deploy, image or config change | `configuration_changes` in the root entity's `get_entity_health` first. If it is empty and a deploy is suspected, `get_symptoms(symptom_name="VersionChanged", entity_types=["ComputeSpec"])`, not `get_events`, which does not cover deployments |
| Did a deploy cause this | `reliability_delta(service=)`: a REGRESSION needs a new Critical or High diagnosis after the release; metric shifts alone give at most a WARNING |

- `get_symptoms` takes `lookback_hours` as an interval-overlap filter. For a
  stated window ("the last hour") set `active_only=false` and check each
  symptom's `started_at` against it yourself.
- `get_config` is indexed config and may lag the cluster; say so when a
  conclusion rests on it alone.
- When a conclusion depends on state you cannot see (a rollout in progress,
  a config changed since Causely indexed it, why a pod was unschedulable),
  report it as unconfirmed and name the check a human can run.

Keep every call narrow. This is what stops an investigation from reading half
of Causely:

- Start from the root entity (`root_entity_id`). If it is not the entity the
  issue names, investigate the root first. Do not investigate each service in
  `impact_service_graph`; it is the blast radius for the report, not a list of
  things to check.
- Set the window to the incident, not the default: `lookback_hours` is the
  hours since `started_at`, rounded up (minimum 1), on `get_entity_health`,
  `get_events`, `get_logs`, `get_metrics` and `get_symptoms`.
- Pass an entity or diagnosis ID to `get_diagnoses`, `get_symptoms`,
  `get_events` and `get_logs`. Do not call them unfiltered. The sweep's
  `get_issues` (section 5) is the one deliberately broad call.
- Go at most one dependency hop: at most one more `get_entity_health`, on a
  degraded dependency from `service_details`.
- Stop once what you checked confirms or refutes Causely's cause. Do not
  survey the rest of the stack.
- If a Causely call fails, say so in the report, record `READ_STATUS:
  partial` (or `error`), and carry on with what you have.

## 3. Read the code

Clone shallowly into your workspace, the way the deployment policy says
(`gh repo clone` where `gh` exists, otherwise `git clone`), and search
locally; never walk a large repository directory by directory.

```bash
gh repo clone <owner/repo> repo -- --depth=50                     # with gh
git clone --depth=50 https://github.com/<owner/repo>.git repo      # without gh
cd repo
rg -n --hidden -g '!.git' '<exact error string or symbol>'
rg -n '\.BRPop\(' --type go          # the real call site, not the word
git log --oneline -20 -- <path>       # recent changes near the suspect code
gh pr list --state merged --limit 10 --search '<keyword>'   # with gh
```

Use your runtime's file tools for targeted reads once you know the file.

## 4. Finish

### Code fix (`fix_pr`)

1. `git switch -c causely/<issue-id>-<short-slug>`
2. Make the smallest change that fixes the cause. Run the project's own
   formatter or a quick compile/test if it is cheap and available.
3. `git diff --stat` must be non-empty. If the repository already contains
   what your fix would produce, this is not a code fix: re-classify it as
   config drift (`remediation`) or `no_action_needed`.
4. In ACT mode:
   ```bash
   git -c user.name='Causely Investigator' -c user.email='causely-investigator@users.noreply.github.com' \
     commit -am '<title>'
   git push -u origin HEAD
   gh pr create --title '<title>' --body-file /tmp/pr-body.md
   ```
   The PR body starts with the line `causely-issue: ID` (the ledger keys on
   it), then the Causely issue ID and diagnosis, the evidence you verified
   (with what you checked and how), the root cause, the change, and the
   risk. Put the PR URL in your report and in the ledger.
5. In OBSERVE mode: do not commit or push. Put `git diff` output, the PR
   title and the PR body in your report.

### Immediate remediation (`remediation`)

Give the exact command(s) and why they address the verified cause (for
example `kubectl rollout restart deploy/<name> -n <ns>`, or the config value
to revert). You cannot run them: this is a recommendation for a human, who
should check the current state first. Say what Causely showed that supports
it and what you could not confirm.

### No action needed (`no_action_needed`)

Say what you verified that shows nothing needs to change: for example the
exception is caught and handled at file:line, or the config in the
repository and in Causely's indexed config already matches what a fix would
set.

### Skipped (`already_handled`, `out_of_scope`)

One or two sentences: the ledger entry or PR URL, or the namespace and the
scope.

## 5. Sweep mode

For a `[causely-sweep]` request:

1. `get_issues` with `active_only: true`, the scope namespaces
   as `namespace_names` (if the policy has any), and any severity filter the
   sweep prompt asks for. Start with no other filters: a filter on related
   entities can miss an issue whose origin is another service.
2. Page before you decide. A call returns at most 200 issues with a
   `total_count`; while `next_cursor` is set, call again with the same
   filters and `cursor=<next_cursor>`. A cursor only works with the filters it
   was issued for (change one and start a new query). The order is not
   chronological (active first, then severity, then most recent start), so
   sort by `started_at` yourself.
3. Run the ledger lookup once and drop issues that are `already_handled`
   or `out_of_scope`.
4. Group what is left by shared origin before spending effort: issues whose
   `entity_causal_chain` has the same `root_entity_id` (or the same primary
   diagnosis on the same entity) are one incident seen from several services.
   Investigate the group once, with its most severe issue, and list the others
   as covered by it in their OUTCOME blocks. Use `rank_entities(entity_type=,
   mode=)` for "most interconnected", never a loop of `get_topology`.
5. Order the groups by severity (Critical, High, Medium, Low), then oldest
   `started_at` first, and take at most the per-sweep limit.
6. Run the full per-issue procedure on each in turn (still-active check,
   claim, investigate, finish, record). Start each issue's code work in a
   fresh directory (`repo-ID`) so one issue's changes cannot leak into the
   next issue's PR.
7. Report as below.

## Report format

### Single issue

Your final message must start with this block so callers can parse it, then
the explanation in plain prose:

```
OUTCOME: fix_pr | remediation | no_action_needed | already_handled | out_of_scope | blocked
ISSUE: <Causely issue ID>
ENTITY: <entity name> (<namespace>)
ACTION_TAKEN: <PR URL | command you ran | ledger issue URL | none>
SUMMARY: <one or two sentences>
READ_STATUS: ok | partial | not_found | error | skipped
CONFIRMS_CAUSELY: yes | no | partial | not_checked
```

`READ_STATUS` says how much of what Causely knows you could read: `partial`
when a call failed or `get_entity_health` listed `unavailable` sections (name
them in the explanation), `not_found` when Causely no longer has the issue,
`error` when the Causely reads failed altogether, and `skipped` when you
never read the issue (`out_of_scope`, or `already_handled` from the ledger
lookup). `CONFIRMS_CAUSELY` says whether the checks you made bore out
Causely's diagnosis (`yes`), contradicted it (`no`), or did so in part
(`partial`); use `not_checked` when you did not check it. These two lines come
last so a caller that reads only the first five still works.

### Sweep

One OUTCOME block (same fields) per issue you investigated or skipped,
separated by `---` lines, each followed by its short explanation; then a
final block:

```
SWEEP_SUMMARY: listed=<n> investigated=<n> skipped=<n> not_reached=<n>
NOT_REACHED: <comma-separated Causely IDs left for the next sweep, or none>
```

Then, for each investigated issue:

- **Evidence**: each fact you relied on and where it came from (tool and
  arguments, file:line, command). Mark anything you inferred but could not
  confirm as unconfirmed, and say plainly when it rests on Causely's view of
  the cluster alone.
- **Root cause** (or why there is none), with the propagation path from the
  causal chain when it matters.
- **Impact**: the blast radius (affected services from
  `impact_service_graph`), the impacted customers, and the responsible team
  (`get_incident_impact`, or the `causely.ai/team` label).
- **Recommended action**: the diff, PR title and body, or the commands.
- **What Causely got right or wrong**, briefly, when your conclusion differs
  from its diagnosis.
- **Links**: the portal links from the responses (issue, entity, diagnosis).

## Not for this agent

Causely publishes other skills for its MCP server (admin, snapshots,
postmortems). This agent is read-only: do not call Causely's write tools
(`ignore_issue`, `set_service_tier`, threshold and snapshot tools,
`submit_feedback`, ...) even if a runtime lists them or another skill
suggests them. Put what you found in your report instead.
