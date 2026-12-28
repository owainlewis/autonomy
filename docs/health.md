# Independent health watchdog

Autonomy's scheduler records the next expected occurrence and execution receipts in SQLite. To detect trouble even if the scheduler is stopped, invoke the same binary in its standalone read-only mode from an independent process:

```sh
./autonomy -health -db /absolute/path/state.sqlite3 -health-json \
  -health-grace 2m -health-stale-after 65m
```

Omit `-health-json` for human-readable output. The database must already exist. This mode does not load executor configuration, acquire the application lock, run migrations, start the HTTP server or scheduler, execute scripts, repair receipts, enable schedules, or send alerts. It reads a bounded, read-only SQLite snapshot using the application's default rollback-journal mode. A database in WAL mode is reported as unknown without opening SQLite: a nominally read-only WAL connection can create shared-memory or journal sidecars. The watchdog does not use immutable reads that could ignore concurrent writes. Use a dedicated trusted operator with permission to read the database; do not expose it over the network. The path is operator-controlled and must not be replaced or have its journal mode changed while checks run; SQLite reopens it by pathname.

## Reading the report

- `0` / `no-alerts`: no actionable condition was observed in the snapshot. A paused or manual loop, a dry run, a loop awaiting its first/current-revision scheduled receipt and an empty database are all explicitly distinct from a recorded successful execution.
- `1` / `attention`: a scheduled occurrence is overdue beyond grace, the latest relevant attempt failed/timed out/was interrupted, or a running receipt is older than the stale threshold. A known late scheduled admission remains actionable after the schedule advances or is paused, even if its command succeeded. A failed receipt remains actionable after the schedule is paused. Manual success does not hide the last failed scheduled receipt while the schedule remains enabled.
- `2` / `unknown`: required database, schema, receipt or expected occurrence state could not be verified. Investigate access, locks, consistency and scheduler state; absence of evidence is never success.

JSON timestamps are Unix seconds (UTC); human output uses UTC ISO timestamps. Pending and admitted overdue checks use that same whole-second clock precision: they alert only when the stored-second difference exceeds grace. A fraction of a second beyond grace is not evidence of lateness before the next whole-second boundary. Each loop reports its current revision, next expected occurrence, last attempt, last scheduled attempt, last successful real command receipt, consecutive failure counts (all attempts and scheduled-only), and actionable alert keys. `last_verified_effect` is null: this MVP has no independently verified business effect field. A zero exit code or dry run is not evidence of an external outcome. The monitor never selects prompt, credential or run-output columns. Keep operator-supplied loop names and IDs non-sensitive if an adapter will transmit reports.

Grace defaults to two minutes. Set the stale-running age above the longest legitimate command plus cleanup time (default 65 minutes, beyond the supported one-hour executor timeout), and tune both for the actual system. An overdue occurrence may reflect a stopped scheduler or worker capacity; it does not prove the command failed. New scheduled admissions retain their original expected time as `scheduled_for` in the same transaction that advances the schedule. A delayed admission preserves its original `overdue` alert key even if no watchdog saw the stopped scheduler before restart. The report exposes the most recent unrecovered late admission; a later valid, on-time completed scheduled receipt clears the alert (dry-run recovery is scheduler evidence only). Manual success, pausing, failed, running or unknown-occurrence receipts cannot clear it. The original due time remains in the run receipt. Older receipts have `scheduled_for: null`; the original expected time is unknown, not reconstructed. Unadmitted or individually skipped intervals coalesced into the one recorded admission are not a complete historical occurrence ledger.

## External polling and recovery

Run the command from a timer/service independent of Autonomy, with its own health monitoring. A cadence shorter than the grace period is usually useful. Route nonzero exit codes through a separately approved adapter; JSON `alerts[].key` is stable for the same loop/condition/receipt or expected occurrence. Persist adapter deduplication and state-transition history outside the application's database; a fresh failed attempt gets a different key. For an unreadable database, treat the overall `unknown` status as a separate health exception.

Healthy observations need not send notifications. Verify scheduler recovery against a subsequent known on-time completed scheduled receipt and cleared condition; a disabled loop or a disappearing receipt is not proof of recovery. A successful command or dry scheduling receipt still does not verify an external business effect. Never automatically retry a command whose external effects are uncertain. Inspect its evidence and seek the required approval first.

This check is not an alert delivery service, does not install a cron job, and cannot alert when its own host or monitor is down. Independent remote monitoring and approved notification delivery are separate integration work.

A small [independent local notification example](../examples/health/README.md) demonstrates the adapter boundary with an explicit loopback receiver and separate durable state. It is not installed, production-ready, or an external destination integration.
