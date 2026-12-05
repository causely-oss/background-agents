# Triggering investigations

Each variant is one kagent Agent, and every trigger targets an Agent:

| Variant | Agent |
|---|---|
| hermes | `kagent/causely-investigator` |
| opencode | `kagent/causely-investigator-opencode` |
| claude | `kagent/causely-investigator-claude` |
| codex | `kagent/causely-investigator-codex` |
| adk | `kagent/causely-investigator-adk` |

The examples below use the hermes Agent; substitute the one you deployed.
All variants run the same per-issue procedure and report format, and tell
the triggers apart from the message itself.

| Trigger | Who sends it | Message shape | Turn time limit (hermes, opencode) |
|---|---|---|---|
| **Mediator push** | Causely mediator, A2A notification destination | one issue: `Causely ID: <id>` line + notification JSON | `CAUSELY_MAX_TURN_DURATION` (20m) |
| **Scheduled sweep** | kagent ScheduledRun | starts with `[causely-sweep]` | `CAUSELY_MAX_SWEEP_DURATION` (60m) |
| Manual | a person, `kagent agent invoke` / any A2A client | `Investigate Causely issue <id>.` | `CAUSELY_MAX_TURN_DURATION` |

The turn time limits are enforced by the ACP harness (hermes, opencode). The built-in
variants have none of their own; bound a sweep with the ScheduledRun's
`executionTimeout`.

Every run gets its own kagent Session (and Actor), so runs share nothing on
disk. On the hermes and opencode variants the **ledger** (GitHub issues labeled
`causely-investigation` in `CAUSELY_GITHUB_REPO`, see the skill) is what
stops two runs investigating the same Causely issue: each run checks it
first, claims the issue before the deep investigation, and records its
outcome there. The built-in variants have no ledger (no `gh`), so with them
every delivered notification and every sweep candidate is investigated.

## 1. Mediator push (A2A notification destination)

Causely's mediator can deliver notifications straight to kagent over A2A, with
no bridge service. This needs a mediator version whose `A2A` destination
supports kagent 1.0 Agents (the `kagentAgent` URL parameter).

Configure the destination as a Secret in the mediator's namespace, labelled
`causely.ai/notif-config: A2A` (the mediator reads these at startup, so
restart it after a change):

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: notif-config-causely-investigator
  namespace: <mediator namespace>
  labels:
    causely.ai/notif-config: A2A
type: Opaque
stringData:
  notif_config_name: causely-investigator
  notif_config_url: grpc://kagent-controller.kagent.svc.cluster.local:8083?kagentAgent=kagent/causely-investigator&userId=causely-mediator
  notif_config_token: <kagent RPC token for that user>   # omit if kagent runs with insecure auth
  # issue, not defect: an issue notification's objectId is the issue ID that
  # Causely MCP's get_issue_details resolves; a defect's is not.
  notif_config_objecttype: issue
  notif_config_global: "false"
  notif_config_filters_enabled: "true"
  notif_config_filters: |
    [{"field": "severity", "operator": "in", "value": ["High", "Critical"]}]
```

- **URL**: `kagentAgent=<namespace>/<agent>` selects the variant. `userId`
  is the kagent user the mediator acts as (default `causely-mediator`, sent
  as `x-user-id`); the Sessions it creates belong to that user.
- **Token**: a credential kagent's RPC authorization accepts for that user,
  sent as `authorization: Bearer <token>`. It needs permission to send
  messages to this Agent, nothing more.
- **Object type `issue`**: the default, `defect`, delivers root-cause IDs
  that the investigator cannot look up, so every run ends as not found.
- **Types**: the default, `ProblemDetected` only, is what you want; the agent
  is not built to act on resolution notifications.
- **Severity filter**: every delivered notification is an investigation that
  costs tokens unless the ledger or scope check stops it early.

**The first start drains a backlog.** Causely queues notifications for a
mediator until one of its destinations fetches them, with no age limit. A
mediator that had no notification destination before sends every queued
notification of the configured object type the first time it starts with
one, which can be weeks of old, long-resolved issues. They end as
`no_action_needed` after one `get_issue_details` call each, but each is still
a Session and a few model turns.

What the mediator does per notification: one A2A `SendMessage` to the Agent
without a context, with a message ID derived from the notification, so kagent
creates a new Session for it and a retried delivery of the same
notification reuses that Session. It returns once kagent accepts the message
(it does not follow the task). If the Agent's new Session is not ready for
work yet (a burst of cold starts), kagent answers `FailedPrecondition` and
the mediator retries after 15 and 45 seconds. The message is one text part:

````
Causely detected a problem. Investigate it.

Problem: <title> (<diagnosis name>)
Entity: <type> <name>
Severity: <severity>
Causely ID: <issue objectId>
Link: <url>

The full Causely notification:

```json
{"objectId": "...", "type": "ProblemDetected", "name": "...", "severity": "...",
 "entity": {...}, "labels": {"causely.ai/namespace": "...", ...},
 "description": "...", "impactedServices": [...], "link": "..."}
```
````

The agent reads the scope from `labels["causely.ai/namespace"]` before calling
any tool, then the ledger (hermes), then confirms the issue is still active
with `get_issue_details`. Duplicates, resolved and out-of-scope issues end
there, for the cost of a few short model turns.

Results are in kagent: list the Sessions of the mediator's user on the Agent
and read each task; the final message starts with an `OUTCOME:` block. On the
hermes variant the ledger issue in GitHub carries the same block as a comment.

## 2. Scheduled sweep (kagent ScheduledRun)

kagent runs schedules natively. In kagent 1.0.1 a ScheduledRun is created
through the gRPC `kagent.api.v1.ScheduledRunService` (there is no CRD and no
`kagent` CLI command for it) and targets an Agent. Each execution creates its
own Session and sends the configured prompt as one text part.

[`scheduled-sweep.json`](scheduled-sweep.json) is a ready
`CreateScheduledRunRequest` for the hermes Agent: every 30 minutes, sweep
active High/Critical issues, investigate up to
`CAUSELY_MAX_INVESTIGATIONS_PER_SWEEP` of them, with an execution timeout of
65 minutes (above the adapter's 60-minute sweep limit, so Hermes is cancelled
cleanly first). `go test` validates it against kagent's own proto and cron
rules. For another variant, change the Agent and the request ID:

```bash
jq '.agent.name = "causely-investigator-adk" | .requestId = "causely-sweep-adk-v1"' \
  deploy/kagent/scheduled-sweep.json > /tmp/sweep-adk.json
```

Without a ledger (the built-in variants), a sweep cannot tell which issues
were already investigated: each sweep re-investigates the most severe active
issues up to the per-sweep limit. Keep the limit and the schedule small
there, or rely on the mediator push.

The kagent controller serves gRPC reflection, so `grpcurl` works without
proto files:

```bash
kubectl -n kagent port-forward svc/kagent-controller 8083:8083 &

# -plaintext only if your controller listens without TLS; otherwise drop it
grpcurl -plaintext \
  -H "authorization: Bearer $KAGENT_TOKEN" -H "x-user-id: causely-sweeper" \
  -d @ localhost:8083 kagent.api.v1.ScheduledRunService/CreateScheduledRun \
  < deploy/kagent/scheduled-sweep.json

# SCHEDULED_RUN_ID is .scheduledRun.id in the create response.
# Run one now instead of waiting for the schedule:
grpcurl -plaintext -H "authorization: Bearer $KAGENT_TOKEN" -H "x-user-id: causely-sweeper" \
  -d "{\"scheduledRunId\": \"$SCHEDULED_RUN_ID\", \"requestId\": \"manual-$(date +%s)\"}" \
  localhost:8083 kagent.api.v1.ScheduledRunService/TriggerScheduledRun
```

`requestId` makes creation idempotent. To change the schedule or prompt use
`UpdateScheduledRun`; to stop it, set `paused: true` or call
`DeleteScheduledRun`. `ListScheduledRunExecutions` shows each run and its
Session.

What a sweep does (prompt + skill): `get_issues` (active, scoped by
`CAUSELY_SCOPE_NAMESPACES`, High/Critical per the prompt), one ledger lookup
for all of them, drop the handled and out-of-scope ones, then investigate the
most severe remaining issues one at a time up to the limit, claiming and
recording each in the ledger. It ends with one OUTCOME block per issue and a
`SWEEP_SUMMARY` / `NOT_REACHED` block; issues not reached are picked up by the
next sweep.

The sweep and the mediator can overlap: a pushed issue being investigated is
claimed in the ledger, and the sweep skips it (and vice versa).

## 3. Manually

```bash
SESSION=$(kagent agent session create --agent causely-investigator -o json | jq -r .session.id)
kagent agent invoke --session "$SESSION" -S --task "Investigate Causely issue $ISSUE_ID."
```

(`kagent` talks to `http://localhost:8083`; port-forward
`svc/kagent-controller` or pass `--api-url`/`--gateway-url`.)

Add `force` to the task to investigate an issue the ledger says was handled
recently (hermes). Follow-up questions go to the same Session and continue
the same conversation.

To pull just the outcome:

```bash
kagent agent invoke --session "$SESSION" --task "Investigate Causely issue $ISSUE_ID." \
  | grep '^OUTCOME:'
```

## Slack

Hermes ships a Slack gateway, but it is a separate long-running Hermes
process, not the ACP path this harness uses, so it does not run inside the
kagent Actor. The old "Fix it" button on Causely's Slack alert has no direct
replacement; a Slack workflow can call the manual commands above.
