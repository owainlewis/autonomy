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

Successful operations return JSON. Receipts/outcomes come from the service; a dry-run receipt does not establish production effects. The CLI has no general receipt write operation, live-enable flag, or shell/argv execution.

Use stdin JSON for a mutation, with a caller-selected stable request ID for loop/proposal changes and current version for edits and pauses. A new context uses expected version 0.

```sh
printf '%s' '{"body":"Inspect synthetic evidence","expected_version":0}' |
  autonomy agent context upsert project-notes

printf '%s' '{"request_id":"candidate-001","definition":{"name":"Discover","trigger":"manual","interval_min":0,"executor":"synthetic","definition":"Inspect fixture evidence","authority":"Read only","evaluation":"Return one candidate"}}' |
  autonomy agent proposal create

printf '%s' '{"request_id":"pause-001","expected_version":1}' |
  autonomy agent loop pause LOOP_ID
```

Use `loop create`, `loop edit ID` or `proposal edit ID` with a definition; `proposal pause ID` proposes a pause. Direct changes and dry runs are authorized solely by the server's grant. `loop dry-run ID` requests a dry-run receipt, not live execution.

An unsuccessful or lost response does not prove the action did not happen. Reconcile mission state before retrying. Reuse a request ID only for an identical intended mutation; resolve version conflicts explicitly. The client never retries automatically.
