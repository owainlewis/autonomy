# Agent CLI

The local agent tool uses Autonomy's scoped bearer API, not administrator cookies or an MCP server. Supply the operator-granted token through the process environment as `AUTONOMY_AGENT_TOKEN`. Never put it in command arguments, prompts, repository files or logs. The default `AUTONOMY_URL` is `http://127.0.0.1:8796`; only explicit loopback HTTP IPs and ports are supported. The client uses no proxy or redirects.

```sh
autonomy agent mission
autonomy agent status
autonomy agent context list
autonomy agent context get project-notes
autonomy agent loop list
autonomy agent proposal list
autonomy agent receipt list
```

Successful operations return JSON. Receipts/outcomes come from the service; a dry-run receipt does not establish production effects. The CLI has no general receipt write operation, arbitrary live-enable flag, manual live run, or shell/argv execution.

Use stdin JSON for a mutation, with a caller-selected stable request ID for loop/proposal changes and current version for edits and pauses. A new context uses expected version 0.

```sh
printf '%s' '{"body":"Inspect synthetic evidence","expected_version":0}' |
  autonomy agent context upsert project-notes

printf '%s' '{"request_id":"candidate-001","definition":{"name":"Discover","trigger":"manual","interval_min":0,"executor":"Synthetic success","definition":"Inspect fixture evidence","authority":"Read only","evaluation":"Return one candidate"}}' |
  autonomy agent proposal create

printf '%s' '{"request_id":"pause-001","expected_version":1}' |
  autonomy agent loop pause LOOP_ID
```

Use `loop create`, `loop edit ID` or `proposal edit ID` with a definition; `proposal pause ID` proposes a pause. Direct changes and dry runs are authorized solely by the server's grant. `loop dry-run ID` requests a dry-run receipt, not live execution.

An unsuccessful or lost response does not prove the action did not happen. Reconcile mission state before retrying. Reuse a request ID only for an identical intended mutation; resolve version conflicts explicitly. The client never retries automatically.

## Agent-owned scheduled loops

Only a token whose owner explicitly granted scheduled execution can activate its own paused/dry scheduled loop within the configured executor, minimum cadence, cap and expiry. Read the current version from mission, then explicitly activate a draft:

```sh
printf '%s' '{"request_id":"activate-001","expected_version":3}' |
  autonomy agent loop activate LOOP_ID
autonomy agent status
```

Activation schedules future work; it is not a manual live run. The API may reject a revoked/expired token, unowned loop, missing execution grant or stale version. A successful activation receipt is an applied proposal, not a verified effect. The mission and status output preserve the service's `live_bindings` array (active, paused or held), authorized version, held reason and review-required flag. Older API-first versions omit that field; do not infer activation capability from its absence. Pause before editing an active agent-owned loop. An ordinary pre-admission hold needs the condition resolved and explicit reactivation. A failed, interrupted or timed-out grant-admitted run has review_required and needs owner reconciliation/takeover before separate owner execution. Do not automatically retry or bypass it.

### Explicit handoffs (local candidate)

`autonomy agent handoff list` reads the scoped mission handoff queue.
Use the durable source run ID and explicit stable action ID; never assume an
outcome's free-text next action was dispatched.

```sh
printf '%s' '{"source_run_id":"SOURCE_RUN_ID","action_id":"verify-001","next_action":"Verify one local artifact","acceptance":"Expected digest matches"}' |
  autonomy agent handoff create

printf '%s' '{"request_id":"claim-001","expected_version":1,"loop_id":"VERIFIER_LOOP_ID"}' |
  autonomy agent handoff claim HANDOFF_ID

printf '%s' '{"request_id":"resolve-001","expected_version":2,"status":"held","evidence":"Artifact missing; stop for review"}' |
  autonomy agent handoff resolve HANDOFF_ID
```

For completed resolution, replace held with completed, provide a distinct
successful actual `verification_run_id` on the pinned verifier loop after
claim, and report the observed acceptance evidence. Use the existing
owner or explicitly granted scheduled execution path separately; claiming
does not grant commands, schedule work or dispatch a job. No automated
retry/reclaim or effect verification is provided.
