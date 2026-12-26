# Quickstart: build your first mission

In ten minutes, create a goal, run a harmless local loop, and examine a real execution receipt. You do not need an AI account, a hosted service or a database server. This is a local synthetic demonstration, not an agent accomplishing an external business task.

## 1. Start Autonomy

Use an approved binary archive once one is available. [Release and install guidance](releasing.md) explains how to verify a candidate; no public release or installer is promised by this guide. For a source checkout on macOS or Linux, install the Go version in `go.mod` and run:

```sh
CGO_ENABLED=0 go build -trimpath -o autonomy .
demo=$(mktemp -d)
python3 examples/configure.py > "$demo/config.json"
./autonomy -config "$demo/config.json" -db "$demo/state.sqlite3" -listen 127.0.0.1:8796
```

The Python helper only prints an allowlist of local fixture scripts. Each has a fixed path and working directory, ten-second timeout, and no inherited credential variables. Keep this separate database for the example; the app will not use your existing workspace. If the port is busy, use another loopback port and change the browser URL accordingly.

Open [http://127.0.0.1:8796](http://127.0.0.1:8796) and create your own local administrator account. Autonomy has no default username or password. Keep it on loopback. Use a unique password; do not put it in a config or a prompt.

## 2. Give a system a goal

A mission is a durable goal with the context, operating loops and evidence needed to pursue it. Start with one outcome, not a list of tools. Create a **New system** (the record that owns the mission):

| Field | Value |
| --- | --- |
| Name | Local proof |
| Goal | Distinguish dry, successful, failed and streaming local execution receipts without external effects. |
| Description | Synthetic fixtures only. No network, customer data, credentials or external action. |

This goal is intentionally small. A real mission might be “Reduce unanswered support questions within one business day” or “Keep product releases healthy.” Define what good looks like and what is outside the agent's authority before it starts acting.

## 3. Add a loop and run it dry

Create a **New loop** within Local proof. Select **Synthetic success**, choose a manual trigger, leave automatic triggers disabled and dry run by default enabled. For the description, write “Run the operator-configured local fixture.” For authority, “Execute this fixture only.” For evaluation, “Exit 0 and the expected message.” Save.

Choose **Dry run**. A receipt should appear with status **Dry run**, no ordinary exit code, and no script execution. Then **Run now** is the explicit real execution of the harmless configured fixture; it is not a request to trigger a real business action. Wait for the persisted receipt. It should report **Succeeded**, exit `0`, and:

```text
Synthetic success; no external action.
```

Check the loop version, executor and source. A dry run only demonstrates the control flow. A successful exit is evidence that the configured process ended; it is not verification that a business result occurred.

## 4. Observe a failure, not just a green check

Add two more manual loops, leaving automatic triggers disabled and dry by default:

| Loop | Configured script | Expected real receipt |
| --- | --- | --- |
| Exercise failure | Synthetic failure | Failed, exit `7`, expected synthetic error |
| Observe progress | Synthetic stream | Succeeded, exit `0`, first output appears before the final line |

For each, explicitly Run now after reviewing the configured local script. The negative control is deliberately wrong; a failed receipt is the correct system behaviour. Review it rather than retrying blindly. The stream fixture shows incremental output before the process exits.

Expected result: one system, three manual loops, four actual receipts (one dry, one success, one failure, one streaming success). All schedules remain disabled. The logs, timestamps and run IDs come from your local execution; there are no external effects to verify.

## 5. Stop and inspect independently

Stop the service with Ctrl-C. The database is retained. Restart using the same `-db` and config paths to inspect previous receipts. The independent read-only health check can observe the failed receipt even while the service is stopped:

```sh
./autonomy -health -db "$demo/state.sqlite3" -health-json
```

Expect the failure case to make the report `attention` (exit `1`). A monitor or alert adapter is not installed automatically. See [health checks](health.md) for scheduling that independently of the runtime and what `unknown` means. Do not expose this local service directly to the internet.

When ready, move beyond the toy example with the [mission guide](missions.md), [operating guide](operating.md) and [agent interface](agent-api.md). The mission-workspace candidate adds Context, Inbox and Agent access: save a small decision document, give an agent its own short-lived identity, and review its proposed loop changes. Keep the capability and rollout distinction explicit until the integrated build is verified. An agent can drive work only within the authority and evidence you explicitly establish; never hand it your administrator session or secrets as a shortcut.
