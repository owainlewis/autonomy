# Operating Autonomy

## Start locally

Run the binary with `./autonomy -config config.example.json` and open `http://127.0.0.1:8796`. On first launch create your own administrator username/password (no default). The server binds loopback only. SQLite state defaults to `autonomy-go.sqlite3`; use `-db /absolute/path/state.sqlite3` for a separate instance. Stop it before backing up the database. A file lock prevents a second service instance against that database.

## Configure trusted scripts

The operator, not the UI, selects an absolute executable, fixed argv array, absolute working directory, timeout, and explicit environment variable **names** to inherit. Never put credentials in the configuration, arguments, prompt or output. For development copy the example config to a separate local file, or generate the runnable synthetic examples described in [examples](../examples/README.md).

```json
{"executors":{"hello":{"path":"/usr/bin/printf","args":["%s\\n","Hello"],"dir":"/tmp","timeout_seconds":5,"environment":[]}}}
```

An operator can configure an installed agent CLI or shell/Python/Go script. The service never appends the editable loop description as a shell command. Use a dedicated least-privilege OS identity, restricted working directory and appropriate network/tool constraints. CLI execution is not a general-purpose sandbox. The UI can select only an operator-configured script. Config changes require a reviewed restart.

For an agent script that actually consumes an operator-authored text template, set an absolute `prompt_file` inside its fixed working directory, plus a non-sensitive `runtime_input` description. The authenticated Definition view shows the startup template/source/SHA256, not a historical per-run snapshot. The operator must ensure script and file match. Changed template content before a real run is refused and pauses its loop. Generic scripts need no prompt.

## Runs and health

Manual or interval scheduling uses at most four workers and prevents overlapping active runs of the same loop. Dry runs do not invoke commands. Disabled schedules remain disabled. On restart one overdue occurrence may be processed; missed occurrences are not replayed in bulk. Interrupted receipts, timeout and uncertain effects pause the loop until human review. Direct-parent exit terminates members of its owned process group before release; escaped daemonizing descendants are not contained.

Combined stdout/stderr is bounded to 32 KiB plus receipt markers and persisted incrementally. Ordinary process exit code is recorded; no ordinary exit status means null. A successful exit is not independent verification of any external effect. Do not print private data or secrets; logs are durable.

## Local access and future integrations

Business API endpoints require the valid administrator session. `GET /api/state` and `GET /api/runs/{id}` read state/receipts; `POST /api/loops/{id}/run` accepts only a dry-run flag and returns a run ID. Writes require the exact same-origin header. Loopback login uses bcrypt cost 12, hashed expiring session tokens, HttpOnly/SameSite Strict cookies and per-process attempt throttling. The local HTTP cookie is not Secure.

For private VPS experiments use SSH tunneling to loopback. Before exposing anything to a network, independently review authentication/authorization and TLS/Secure-cookie behavior. No team identity, general MCP transport, independent alerting or production runtime is included yet. Do not put a public proxy in front of the current MVP.

## Proposed code-first configuration

[Example YAML](../examples/system.proposed.yaml) is a design illustration only. Today editable system/loop definitions are SQLite state and the operator JSON is the actual executor allowlist. Future deployment should reconcile one versioned system definition from Git, record deployed revision, and prevent conflicting editable sources of truth. Secret references must resolve through an authorized store, never raw YAML values.
