# Optional agent connectivity

The fixed [Codex ping script](../../scripts/codex-ping.sh) consumes [this prompt](../../scripts/prompts/codex-ping.txt): return PONG and nothing else. It requires an already installed and legitimately authenticated Codex CLI, plus Python 3 for result validation. It runs with read-only sandbox, disabled shell/plugins/search, ephemeral working directory and no approval escalation. It rejects unexpected tool activity or a non-PONG result.

To try it, deliberately add an operator config entry with the absolute script path, argv containing absolute Codex and Python executable paths, fixed working directory (the scripts folder), timeout and only necessary environment variable names. Set the `prompt_file` to the absolute path of the bundled prompt and declare runtime input as none. Keep the loop manual and dry-run by default, then explicitly run it. Never pass real business data or credentials to this connectivity example.

Other trusted agent CLIs can be wrapped in similarly bounded scripts. The default example config makes no model calls.

## Keep large handoff evidence local

The optional Python 3 [handoff evidence adapter](handoff_evidence.py) stores evidence as a private, content-addressed artifact and submits only its path, byte count and SHA256 (within the 2,000-byte API limit). Use a mission-specific, trusted, owner-only workspace, never a shared directory or a repository; the artifact is not uploaded or automatically available to other computers. Do not store credentials or other sensitive data.

Keep the scoped `AgentCLI(binary, url, token)` instance in memory and use `session.claim(handoff_id, claim_payload)` to obtain the exact claim receipt (the adapter records it in memory). After a separate verifier run and an evidence-based decision, call `resolve_compact(session, claimed, payload, workspace)`, where `claimed` is the exact claim receipt and `payload` is the ordinary resolve document. Use `held` when the effect is unknown. `completed` remains reported verification, not a verified business effect.

For an already attempted oversized resolution, catch only `RejectedResolution` from that same session and call `recover_oversized(session, claimed, payload, rejection, workspace)`. It re-reads the exact claim and changes only the evidence field, retaining the original request ID and verification receipt. It will not retry timeouts, ambiguous responses, stale/foreign claims or unrelated rejections. If a compact request fails, inspect state; never rerun the underlying work merely to repair its metadata.
