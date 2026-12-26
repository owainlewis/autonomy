# Optional agent connectivity

The fixed [Codex ping script](../../scripts/codex-ping.sh) consumes [this prompt](../../scripts/prompts/codex-ping.txt): return PONG and nothing else. It requires an already installed and legitimately authenticated Codex CLI, plus Python 3 for result validation. It runs with read-only sandbox, disabled shell/plugins/search, ephemeral working directory and no approval escalation. It rejects unexpected tool activity or a non-PONG result.

To try it, deliberately add an operator config entry with the absolute script path, argv containing absolute Codex and Python executable paths, fixed working directory (the scripts folder), timeout and only necessary environment variable names. Set the `prompt_file` to the absolute path of the bundled prompt and declare runtime input as none. Keep the loop manual and dry-run by default, then explicitly run it. Never pass real business data or credentials to this connectivity example.

Other trusted agent CLIs can be wrapped in similarly bounded scripts. The default example config makes no model calls.
