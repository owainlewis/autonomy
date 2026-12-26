# Autonomy

<img src="assets/autonomy.svg" alt="Autonomy logo" width="72"/>

**Autonomy is an open-source platform for autonomous systems engineering.**

Build systems that work towards meaningful goals, without managing every agent task by hand.

Autonomy is designed for the work that needs more than a chatbot or a generic automation canvas: ongoing business responsibilities, independent operating loops, bounded agent authority, and evidence of what actually happened. Our ambition is to make it the best platform for this engineering discipline, designed specifically for autonomous agents rather than generic automation.

A **system** owns a durable goal. Its **loops** perform independently triggered work. The control plane owns scheduling, execution state and receipts; the agent or software does the work. Run any trusted script or agent harness, such as Codex, Claude Code or another CLI, without coupling the system to a particular model or provider.

## Quickstart

The current MVP is a self-hosted, single Go binary with an embedded UI and SQLite. No external database, queue or frontend server is required.

Build on macOS or Linux with Go (see `go.mod` for the required version). With [just](https://github.com/casey/just) installed:

```sh
just build
./autonomy -config config.example.json
```

Without just, the equivalent build is `CGO_ENABLED=0 go build -trimpath -o autonomy .`.

Open **[http://127.0.0.1:8796](http://127.0.0.1:8796)**, create your local administrator account, and start with a dry run. The starter configuration uses harmless local commands; no AI provider credentials are required. New loops are paused and dry-run by default; create your first system from the empty workspace.

Once you have an approved binary archive, the same run command works without Go installed. See [release and install guidance](docs/releasing.md) for checksum verification, supported targets and safety requirements. No public download or signed release has been published yet.

## What you can do today

- Define systems with visible goals and manual or interval-scheduled loops.
- See independent loop states in Map, manage definitions in Loops, and inspect execution history in Runs.
- Select operator-configured scripts, see their configured prompt source where supplied, and observe bounded live stdout/stderr, exit status and durable receipts.
- Start with dry runs; prevent overlapping execution of the same loop; pause on interrupted or uncertain effects.
- Use local password authentication and a single loopback HTTP API.

## Design direction

Read the [product vision](vision.md) for the goals and the near-term success criteria.

**Code-first, UI-operated.** Version systems, triggers, scripts, prompts, authority and evaluation in Git; reconcile one deployed revision with the interface, and make drift visible. Read-only YAML planning validates desired definitions and previews drift; YAML deployment, independent missed-run/failure alerts, scoped agent identities, team access and an authenticated manager API/MCP adapter are roadmap work, not current features.

Use deterministic software where it can reliably do the work and agents where contextual judgement helps. A zero exit code is execution evidence, not proof of a valuable business outcome. Keep the operating loop and its improvement loop distinct; measure quality, recovery, cost and human review time.

## Safe examples and development

- [Runnable local examples](examples/README.md): success, failure and incremental output scripts; optional bounded agent connectivity.
- [Operating guide](docs/operating.md): script configuration, prompt templates, execution boundaries and local/VPS considerations.
- [Independent health watchdog](docs/health.md): read-only checks for missed schedules, failed/stale receipts and unknown database state.
- [Contributing](CONTRIBUTING.md): run `just check` before a pull request.
- [Security](SECURITY.md): threat model, limitations and reporting.

This MVP is **local and single-user**, not a production multi-tenant service. Trusted scripts execute with the service OS identity, not a general sandbox. Keep the listener on loopback; use reviewed TLS, access control and least-privilege identities before remote exposure. No production uptime, independent monitoring, or broad autonomous authority is promised.

## License

MIT. Self-host the software under the [MIT License](LICENSE). A future paid managed service is compatible with that model. Dependency notices and full-history security review remain release gates.
