# Agent interface and authority

An agent should operate Autonomy through a narrow mission interface, not by editing SQLite, inventing executable commands, or borrowing your administrator login. A mission's goal and context guide its decisions. Operator-configured executors define what can actually run; run evidence records what happened. This separation makes an agent's harness replaceable without handing it broader privileges.

## Current local interface (owner)

The local administration API is same-origin and session-authenticated. It is for the operator and the embedded browser, not for giving a general-purpose agent owner privileges. These endpoints exist in the current baseline:

| Method | Route | Purpose |
| --- | --- | --- |
| GET | `/api/state` | Read systems, loops, configured executor labels and state |
| POST | `/api/systems` | Owner creates a system with `name`, `goal`, `description` |
| POST | `/api/loops` | Owner creates a loop with `system_id`, `name`, `trigger`, `executor`, `definition`, `authority`, `evaluation`, `enabled`, `dry`, `interval_min` |
| POST | `/api/loops/{id}/run` | Owner requests a run with `{"dry":true}`; returns a new receipt (HTTP 202) |
| GET | `/api/runs/{id}` | Read the persisted execution receipt |

Writes require a valid owner session and exact local `Origin`. Do not place the cookie in an agent prompt. The [Quickstart](quickstart.md) uses the UI rather than handling an administrator cookie in a shell. Dry is the default for manual requests; setting `dry:false` explicitly invokes the configured executor. Never use that for external effects until separately authorised and independently tested.

The receipt distinguishes execution status, ordinary exit code (nullable), version, executor digest, source, timestamp and bounded output. A successful exit is not proof of a real-world outcome. Use the [health watchdog](health.md) independently of the scheduler to detect missed and failed runs.

## Mission-level tools (mission-workspace candidate)

This interface is for a scoped agent, not an owner. In the mission-workspace candidate, an owner can create a short-lived revocable token from **Agent access**, choose only executor labels the agent needs, and optionally allow it to manage its own disabled, dry-run loops under a count and interval limit. Copy the token once to the intended local agent's secret mechanism; do not put it in context, configuration, terminal history, or a transcript. Do not share your owner session. The listener is loopback-only; this is not a remote team or general MCP service.

A conservative first grant has the single `Synthetic success` executor (from [Quickstart](quickstart.md)), a short expiry and direct draft-loop management disabled. The agent reads its own goal/context, updates a document with its expected version, and proposes an allowed loop. The owner reviews it in Inbox. Applying a proposal creates or changes a disabled/dry loop; it does not enable real scheduled effects.

### Owner operations

These routes require the owner cookie with the exact same origin for writes. Use the UI in normal operation; never disclose that cookie to an agent. An agent cannot mint tokens, approve its own proposals, access other missions or change its own permissions.

| Method | Path | Request / purpose |
| --- | --- | --- |
| GET | `/api/missions/{system_id}` | Read the mission workspace (the durable system ID remains unchanged) |
| PUT | `/api/missions/{system_id}/context/{key}` | `{"body":"Decision and evidence", "expected_version":0}` for a new document; use current version for updates |
| POST | `/api/missions/{system_id}/agents` | `{"name":"local-researcher", "ttl_minutes":60, "executors":["Synthetic success"], "can_manage_draft_loops":false, "max_loops":3, "min_interval_minutes":15}`; HTTP 201 grant and one-time token |
| DELETE | `/api/missions/{system_id}/agents/{agent_id}` | Revoke this identity |
| POST | `/api/missions/{system_id}/proposals/{proposal_id}/apply` | `{}`; review and apply safely |
| POST | `/api/missions/{system_id}/proposals/{proposal_id}/reject` | `{}`; reject without applying |

Expiry is 1–10,080 minutes; loop limit 1–50 (default 10); minimum interval at least five minutes (default 15). Prefer shorter grants. Context keys are 1–80 characters, starting alphanumeric, then alphanumeric, dot, underscore or hyphen; body maximum 32,768 bytes. Context updates use optimistic versioning; re-read and reconcile a conflict rather than blindly overwrite. There is no context-delete operation. Time fields are Unix seconds.

### Agent operations

Send `Authorization: Bearer <mission token>` (not an owner cookie). These are local operations only. Use a process with no other mission or administrator credential available.

| Method | Path | Request / purpose |
| --- | --- | --- |
| GET | `/api/agent/mission` | Read `{system_id,name,goal,description,loops,contexts,proposals,outcomes,agents}` within the grant; recent execution metadata, not raw output |
| PUT | `/api/agent/context/{key}` | `{"body":"…", "expected_version":0}` for create, current version for update |
| POST | `/api/agent/proposals` | Submit a create/edit/pause loop proposal with unique `request_id`, action and allowed definition; include loop ID/current version when revising |
| POST | `/api/agent/loops` | Same request shape; permitted grant-owned draft changes can apply directly, otherwise review is required |
| POST | `/api/agent/loops/{loop_id}/dry-run` | `{}`; dry-run a permitted grant-owned loop, never invoke a real command |

Here is a small Python example using only the standard library. Run it in the disposable local mission after creating the conservative grant in Agent access. The token is entered without echo and is never printed, logged or written to disk. This creates one context document and submits one paused/dry proposal; it does not run an executor, enable a schedule or contact a provider. If you cannot verify the listener or exact mission, stop before changing anything.

```python
from getpass import getpass
import json
from urllib.request import Request, urlopen
from uuid import uuid4

base = "http://127.0.0.1:8796"
token = getpass("Local mission token: ")

def call(method, path, body=None):
    data = None if body is None else json.dumps(body).encode()
    request = Request(base + path, data=data, method=method, headers={
        "Authorization": "Bearer " + token,
        "Content-Type": "application/json",
    })
    with urlopen(request, timeout=10) as response:
        return json.load(response)

mission = call("GET", "/api/agent/mission")
if mission["name"] != "Local proof" or "without external effects" not in mission["goal"]:
    raise SystemExit("Wrong mission: stop before making any change.")
# Confirm the synthetic goal in your approved local workspace first.
# Use a fresh document key and one request ID; reuse that ID only for the
# exact same proposal if delivery is uncertain.
context_key = "local-proof-" + uuid4().hex[:12]
request_id = str(uuid4())
print({"context_key": context_key, "request_id": request_id})
call("PUT", "/api/agent/context/" + context_key, {
    "body": "Only synthetic local executions; no provider or customer effects.",
    "expected_version": 0,
})
proposal = call("POST", "/api/agent/proposals", {
    "request_id": request_id,
    "action": "create",
    "definition": {
        "name": "Check local fixture",
        "trigger": "manual",
        "interval_min": 0,
        "executor": "Synthetic success",
        "definition": "Run only the configured local synthetic fixture.",
        "authority": "No external effects; owner review required.",
        "evaluation": "Exit 0 and the expected fixture output.",
    },
})
print({"status": proposal.get("status"), "id": proposal.get("id")})
```

Review the proposal in Inbox and apply or reject it as owner. Status is `pending`, `applied` or `rejected`; a directly applied change additionally reports `direct:true` and `applied_loop_id`. Do not infer approval from HTTP success alone. If delivery is uncertain, read mission state before retrying; do not blindly rerun the example with a new request ID. A repeated exact create/edit/pause request ID is idempotent, but each dry-run call creates its own receipt. Direct-management grants only manage their own disabled/dry loops under scope, max count and minimum interval; the configured executor fingerprint is pinned when the grant is issued. They cannot change or dry-run a loop the owner already enabled. A legacy loop or change outside direct scope requires owner review, and proposals remain limited to the grant’s allowed executor labels. Revoke or let the grant expire to block future requests immediately; owner-managed activation is separate. An agent never enables a live schedule. Use owner Runs to inspect raw execution evidence; mission views expose recent metadata without raw logs.

### Structured result is not independent verification

A trusted script may emit one line of structured outcome evidence on successful real execution:

```text
AUTONOMY_OUTCOME_JSON:{"outcome":"Local fixture read successfully","evidence":"Expected line matched","blocker":"","next_action":"Review receipt"}
```

Use `source_url` only for a genuine safe source link where needed; do not include credentials or private identifiers. This is a reported outcome, not an independently verified external effect. Raw execution logs and exit status remain available. A dry run, malformed output, failure or absence of a trustworthy receipt must not become a business success. See [mission design](missions.md) for evaluation and authority and [health](health.md) for independent monitoring.

The scoped capability is a local candidate feature pending integrated verification and release; provider integration, live agent-controlled schedules, arbitrary command execution, shared team authentication, a generic MCP transport, and remote deployment are not included here.
