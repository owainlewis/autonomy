# Independent local notification example

Run this one-shot example on a timer independent of the scheduler, only after configuring an approved **local** receiver. It does not install schedules, use credentials, start Autonomy, or send to a remote destination. Use an operator-owned private directory and non-sensitive loop names/IDs. The receiver must accept POST /alerts, returning 2xx only after it has durably accepted the message, and should use the supplied Idempotency-Key. This is demonstration software, not a production delivery service.

```sh
python3 examples/health/notify.py --binary /path/to/autonomy \
  --db /path/to/autonomy.sqlite3 --state /private/path/alerts.sqlite3 \
  --receiver http://127.0.0.1:9000/alerts
```

Keep its state separate from Autonomy's database. State binds to the chosen DB, destination and grace period. Healthy checks are quiet. One stable alert key sends once after acknowledgment; connection failure before sending is retried at the next observation, while an HTTP rejection, disconnect after sending, or interrupted send is uncertain and held for receiver reconciliation. Monitor its exit status independently (0 quiet, 1 actionable observed, 2 unknown or pending/uncertain delivery). Inspect held rows with a local SQLite reader; never delete state or reset an uncertain delivery blindly. A watchdog-wide unknown is deduplicated within one continuous unreadable episode; a subsequent readable snapshot closes that episode, and a later unknown has a new key. Loop-level current-definition sentinels can likewise start a new episode only after verified same-revision recovery; concrete receipt and due-time keys never recycle. Unknown watchdog errors are not proof of failed execution. A definitely unsent alert can be resolved by proved recovery; uncertain delivery remains held even after recovery. Recovery is recorded locally only after a new same-revision, valid on-time scheduled receipt, not a manual success or a disappearing alert; it is explicitly scheduler-only, and a dry run may clear overdue scheduling evidence but cannot prove recovery of a failed real command. A changed revision or disappeared condition alone is not recovery. No receipt proves a business effect. No automatic work replay.

This example cannot detect loss of its own host. A separately approved remote monitor and destination remain distinct integration work.

To reproduce the local proof against a built binary (Python 3, no external service):

```sh
just build
python3 examples/health/prove.py --binary ./autonomy
```

It starts and stops a real scheduler in a temporary directory, sets the synthetic loop's due times to shorten the experiment, checks the read-only health path while the scheduler is stopped, uses loopback-only receivers and tests acknowledgment, connection refusal, uncertain response, durable deduplication and on-time scheduler recovery. It shuts down all fixture processes and removes only the temporary fixture. It does not prove external business effects.
