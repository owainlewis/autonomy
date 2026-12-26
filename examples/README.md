# Runnable examples

Start with local deterministic scripts. No provider account, credentials or network service is required. The [ten-minute mission quickstart](../docs/quickstart.md) walks through three independent loops, four execution receipts, and an intentional failure.

From the repository root, run:

```sh
python3 examples/configure.py > example-config.json
./autonomy -config example-config.json -db examples-demo.sqlite3
```

The optional Python helper generates absolute paths for your local checkout; it does not execute commands or overwrite a file itself. Choose the generated scripts in a manually triggered, disabled-by-default loop. Start with a dry run, then use Run now to see actual execution.

- **Synthetic success:** writes a message and exits 0.
- **Synthetic failure:** writes an error and exits 7.
- **Synthetic stream:** prints one line, waits, then prints another line, so the UI can show incremental output before exit.

[Optional agent connectivity](agent/README.md) uses an already installed/authenticated CLI with a fixed PONG prompt; it is not enabled by the starter config. [Example system YAML](system.proposed.yaml) supports read-only validation/planning; it cannot be imported or executed yet. See the operating guide.

## Cheap preflight before agent work

Polling need not mean prompting. This optional local example fingerprints only
a synthetic queue revision. Identical input skips the simulated expensive
step; a relevant change triggers one counted fixture call. It persists its
checkpoint in a separate SQLite file across process restarts and serializes
calls against that file. No model or network is used.

Use a fresh, private scratch directory:

```sh
scratch="$(mktemp -d)"
printf '%s\n' '{"queue_revision":"A"}' > "$scratch/input.json"
python3 examples/preflight/check.py "$scratch/input.json" "$scratch/preflight.sqlite3"
python3 examples/preflight/check.py "$scratch/input.json" "$scratch/preflight.sqlite3"
printf '%s\n' '{"queue_revision":"B","simulate_failure":true}' > "$scratch/input.json"
# Expected exit 7; the prior successful checkpoint stays A.
python3 examples/preflight/check.py "$scratch/input.json" "$scratch/preflight.sqlite3"
printf '%s\n' '{"queue_revision":"B"}' > "$scratch/input.json"
python3 examples/preflight/check.py "$scratch/input.json" "$scratch/preflight.sqlite3"
```

The four calls produce completed, no change, failed, completed. To use this
with Autonomy, add an operator-configured executor with the absolute Python
interpreter path (`command -v python3`), fixed args consisting of the absolute
script, input and checkpoint paths, the scratch directory as its working
directory, timeout 10 seconds, and no inherited environment names. First dry
run, then Run now; schedule only after the real input and authority are
reviewed. The fixture's changed/unchanged outcomes appear in receipts, but
they are script-reported, not evidence of an external effect. The native
scheduler still records a run for each poll.

Choose a stable event ID or fingerprint of the fields that actually matter
(include relevant prompt/tool/config versions when applicable), not timestamps
or an entire noisy response. Set a cadence that matches how often inputs
change. Prefer event triggers where available, back off on errors, cap attempts
and spend, and review persistent failures instead of retrying indefinitely.
This fixture attempts once per invocation; it has no automatic retry. The
SQLite transaction makes the simulated local count and checkpoint atomic.
A real provider call is not part of that transaction: reconcile uncertain
effects and use supported idempotency/resume mechanisms before retrying. This
example does not provide exactly-once remote effects or measured token savings.
