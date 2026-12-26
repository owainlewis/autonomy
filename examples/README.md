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
