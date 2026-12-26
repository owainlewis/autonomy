# Autonomy

<img src="assets/autonomy.svg" alt="Autonomy logo" width="72"/>

**Autonomy is an open-source workspace for building and operating autonomous systems.**

Build systems that work towards meaningful goals, without managing every agent task by hand.

Autonomy is designed for the work that needs more than a chatbot or a generic automation canvas: ongoing business responsibilities, independent operating loops, bounded agent authority, and evidence of what actually happened. Our ambition is to make it the best platform for this engineering discipline, designed specifically for autonomous agents rather than generic automation.

A **mission** is a system with a durable goal. Its **loops** perform independently triggered work. The control plane owns scheduling, execution state and receipts; the agent or software does the work. Run a trusted script or your preferred agent harness, such as Codex or Claude Code, without coupling the system to a model or provider. Give agents clear authority and context, and make their work observable.

## Get started

Build the single Go binary on macOS or Linux (see `go.mod` for the Go version). The embedded UI and SQLite need no external database or frontend server.

```sh
CGO_ENABLED=0 go build -trimpath -o autonomy .
./autonomy -config config.example.json
```

Open **[http://127.0.0.1:8796](http://127.0.0.1:8796)**, create a local administrator account, and give your first system a goal. Start with a dry run of the harmless fixture commands. No AI credentials required. The default bind is loopback; leave it that way.

Follow the **[ten-minute quickstart](docs/quickstart.md)** to create a disposable mission, test real and dry execution, exercise a failure and inspect four actual receipts. For a verified binary candidate, see [installation and release guidance](docs/releasing.md). No public installer or signed release has been published yet.

## What you can do today

- Define systems with visible goals and manual or interval-scheduled loops.
- Open a goal-centric mission workspace with shared versioned context, loop map, run receipts and an inbox of reported outcomes and proposals.
- Give a scoped local agent an expiring grant to propose work or manage its own drafts. An explicit recurring-execution grant can admit only its owned scheduled loops under pinned executor, cadence, count and rolling daily admission limits.
- Select operator-configured scripts, see their configured prompt source where supplied, and observe bounded live stdout/stderr, exit status and durable receipts.
- Start with dry runs; prevent overlapping execution of the same loop; pause on interrupted or uncertain effects.
- Use local password authentication and a single loopback HTTP API.

## Design direction

Read the [product vision](vision.md) for the goals and the near-term success criteria.

**Code-first, UI-operated.** Version systems, triggers, scripts, prompts, authority and evaluation in Git; reconcile one deployed revision with the interface, and make drift visible. Read-only YAML planning validates desired definitions and previews drift. The mission-workspace and bounded recurring grant make local agent operation visible; see [agent interface](docs/agent-api.md) and [agent CLI](docs/agent-cli.md) for the candidate's exact authority boundary. Grant execution is off by default, and agent manual real execution is not supported. YAML deployment, alert delivery, team access and generic MCP remain future work.

Use deterministic software where it can reliably do the work and agents where contextual judgement helps. A zero exit code is execution evidence, not proof of a valuable business outcome. Keep the operating loop and its improvement loop distinct; measure quality, recovery, cost and human review time.

## Safe examples and development

- [Mission design guide](docs/missions.md): goal, context, loops, evidence, authority and improvement.
- [Agent interface](docs/agent-api.md): local API and scoped agent boundary.
- [Agent CLI](docs/agent-cli.md): local agent tool using that same scoped API.
- [Runnable local examples](examples/README.md): success, failure and incremental output scripts; optional bounded agent connectivity.
- [Operating guide](docs/operating.md): script configuration, prompt templates, execution boundaries and local/VPS considerations.
- [Independent health watchdog](docs/health.md): read-only checks for missed schedules, failed/stale receipts and unknown database state.
- [Contributing](CONTRIBUTING.md): run `just check` before a pull request.
- [Security](SECURITY.md): threat model, limitations and reporting.

This MVP is **local and single-user**, not a production multi-tenant service. Trusted scripts execute with the service OS identity, not a general sandbox. Keep the listener on loopback; use reviewed TLS, access control and least-privilege identities before remote exposure. The standalone health check detects missed schedules and failed receipts; independently delivered remote alerts and pre-admission grant-hold alerting are not implemented. No production uptime or broad autonomous authority is promised.

## License

MIT. Self-host the software under the [MIT License](LICENSE). A future paid managed service is compatible with that model. Dependency notices and full-history security review remain release gates.
