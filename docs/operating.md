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

Owner API endpoints require the valid administrator session. The separate [scoped mission agent API](agent-api.md) and [CLI](agent-cli.md) use a one-time, expiring bearer credential and narrow grants; do not share the owner cookie. `GET /api/state` and `GET /api/runs/{id}` read state/receipts; `POST /api/loops/{id}/run` accepts only a dry-run flag and returns a run ID. Writes require the exact same-origin header. Loopback login uses bcrypt cost 12, hashed expiring session tokens, HttpOnly/SameSite Strict cookies and per-process attempt throttling. The local HTTP cookie is not Secure.

For private VPS experiments use SSH tunneling to loopback. Before exposing anything to a network, independently review authentication/authorization and TLS/Secure-cookie behavior. No team identity, general MCP transport, independent alerting or production runtime is included yet. Do not put a public proxy in front of the current MVP.

## Proposed code-first configuration

[Example YAML](../examples/system.proposed.yaml) supports a read-only plan against the operator-configured executor allowlist. From a source checkout:

```sh
python3 examples/configure.py > /tmp/autonomy-examples.json
go run . plan -spec examples/system.proposed.yaml -config /tmp/autonomy-examples.json
```

Add `-db /path/to/existing.sqlite3` to compare existing definitions in a read-only transaction with a three-second query deadline. Use a stable rollback-journal database or snapshot; WAL databases are rejected before opening SQLite to avoid creating sidecars; do not switch journal modes concurrently. Omit it to plan against empty state. The command does not create a database, start a scheduler, inspect run logs, execute scripts, change definitions, or apply the plan. It reports the SHA-256 of the requested spec bytes (not a deployed revision), stable system and namespaced loop IDs, create/unchanged/review-update actions and the names of differing fields. Existing unmatched loops inside a matched system are preserved; name/ID collisions are called out, not adopted. Changes to permissions or dry-run state require review, never silent activation.

A plan requires one strict `autonomy/v1` System, unique lowercase slug IDs and loop names, known manual or interval-scheduled triggers, configured script references, nonempty authority/evaluation, and explicit `enabled: false` / `dryRun: true`. Arbitrary command paths or arguments, unknown fields, noncanonical scalar types, custom tags, aliases, and nonempty secret references are rejected. Actual executor paths and credentials remain operator configuration. Do not place sensitive material in versioned specs.

Today editable definitions are still SQLite state. Applying a plan, deployed revision tracking, Git reconciliation, protected ownership and rollback remain future work; the plan is not a deployment. Secret references must eventually resolve through an authorized store, never raw YAML values.
