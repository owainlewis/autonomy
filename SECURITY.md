# Security

Autonomy is currently an early local, single-administrator MVP. There are no production support or published release guarantees yet.

## Reporting a vulnerability

When GitHub private vulnerability reporting is available for this repository, use **Security → Report a vulnerability**. If it is not yet available, do not post credentials, private run output, reusable exploit details or sensitive proof in a public issue; a private reporting route must be established before public release. Non-sensitive bug reports can use the normal issue tracker.

A useful report includes affected revision, impact, reproducible steps using synthetic data, and a suggested mitigation if known.

## Threat boundary

- The HTTP listener is loopback-only; do not directly expose it to a network. Reviewed TLS, Secure-cookie behavior, access control and scoped identities are required before remote/team access.
- The operator configures trusted executable paths and argv. Commands execute as the service OS user, not in an all-purpose sandbox; use least privilege and isolate network/filesystem access appropriately.
- Local mission agent tokens are one-time, hashed, expiring and revocable. They do not grant owner access. Draft management and real scheduled execution are separate opt-ins; live admission rechecks ownership, configured fingerprint, revision, expiry, cadence, rolling count and one in-flight limit. The fingerprint describes trusted configuration, not executable file bytes, environment values or a sandbox.
- Revocation blocks future admission; already admitted commands may still start or finish. Failed, timed-out or interrupted grant-admitted real runs are held until explicit owner reconciliation and takeover; takeover does not verify effects.
- Prompt templates, logs and state can contain sensitive information. Never place secrets in prompts, command arguments, output, repository files or example data.
- Bounded execution and process-group cleanup reduce accidental runaway work but do not contain daemonized descendants that escape the process group.
- An exit code is not independent evidence of business effects. Pause on uncertainty and verify external state before any retry.

Before public distribution: complete dependency/license review, SBOM/notice review, full-history and artifact audit, signing/provenance design and owner approval.
