#!/usr/bin/env python3
"""One-shot local watchdog notification example. No schedules or external sends."""
import argparse
from contextlib import closing
import fcntl
import http.client
import json
import os
from pathlib import Path
import sqlite3
import subprocess
from urllib.parse import urlsplit

def snapshot(binary, db, grace):
    try:
        result = subprocess.run([binary, "-health", "-health-json", "-db", db,
                                 "-health-grace", f"{grace}s"],
                                capture_output=True, timeout=15, check=False)
        report = json.loads(result.stdout)
        if result.returncode != {"no-alerts": 0, "attention": 1, "unknown": 2}[report["status"]]:
            raise ValueError("exit/report mismatch")
        if not isinstance(report.get("loops"), list) or not isinstance(report.get("checked_at"), int):
            raise ValueError("incomplete health report")
        if report["status"] == "unknown" and not report["loops"] and not isinstance(report.get("error"), str):
            raise ValueError("missing watchdog error")
        return report
    except (OSError, subprocess.TimeoutExpired, ValueError, KeyError, TypeError):
        return {"status": "unknown", "error": "Watchdog process/report unavailable; inspect locally.",
                "checked_at": 0, "loops": []}

def confirmed_recovery(old, loop, grace):
    receipt = loop.get("last_scheduled")
    return (loop.get("enabled") and loop.get("trigger") == "schedule"
            and loop.get("state") in ("execution-receipt", "dry-run-receipt")
            and not loop.get("alerts") and receipt
            and receipt.get("id") != old.get("last_scheduled_id")
            and receipt.get("version") == loop.get("version") == old.get("revision")
            and receipt.get("source") == "schedule"
            and receipt.get("scheduled_for") is not None
            and receipt["started"] >= old["checked_at"]
            and receipt["started"] - receipt["scheduled_for"] <= grace
            and (receipt.get("status") == "succeeded"
                 or (old.get("code") == "overdue" and receipt.get("status") == "dry-run"))
            and receipt.get("finished") is not None)

def sentinel_key(store, loop, alert):
    """Only sentinel conditions recycle. Concrete due/receipt keys never do."""
    source_key = alert["key"]
    if (alert["code"] not in ("missing-next-expected", "invalid-definition")
            or source_key != f'{loop["id"]}:{alert["code"]}:current'):
        return source_key
    row = store.execute("SELECT episode FROM sentinels WHERE key=?", (source_key,)).fetchone()
    episode = row[0] if row else 1
    key = source_key if episode == 1 else f"{source_key}:episode:{episode}"
    previous = store.execute("SELECT recovery FROM alerts WHERE key=?", (key,)).fetchone()
    if previous and previous[0] is not None:
        episode += 1
        key = f"{source_key}:episode:{episode}"
    store.execute("INSERT OR REPLACE INTO sentinels VALUES(?,?)", (source_key, episode))
    return key

def notify(binary, db, state, receiver, grace):
    target = urlsplit(receiver)
    if (target.scheme != "http" or target.hostname != "127.0.0.1"
            or not target.port or target.username or target.password
            or target.query or target.fragment or target.path != "/alerts"):
        raise ValueError("Only explicit http://127.0.0.1:PORT/alerts is supported")
    db_path, state_path = Path(db).resolve(), Path(state).resolve()
    if (db_path == state_path or (db_path.exists() and state_path.exists()
                                 and os.path.samefile(db_path, state_path))):
        raise ValueError("Notification state must not be the Autonomy database")
    os.umask(0o077)
    # Separate, operator-owned state and lock; never overlap sends.
    with open(str(state_path) + ".lock", "a", encoding="utf-8") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        with closing(sqlite3.connect(state_path)) as store:
            store.execute("CREATE TABLE IF NOT EXISTS config(identity TEXT PRIMARY KEY)")
            store.execute("""CREATE TABLE IF NOT EXISTS alerts(
                key TEXT PRIMARY KEY, payload TEXT NOT NULL,
                state TEXT NOT NULL, recovery TEXT)""")
            store.execute("""CREATE TABLE IF NOT EXISTS monitor(
                id INTEGER PRIMARY KEY CHECK(id=1), episode INTEGER NOT NULL, unknown_active INTEGER NOT NULL)""")
            store.execute("INSERT OR IGNORE INTO monitor VALUES(1,0,0)")
            store.execute("CREATE TABLE IF NOT EXISTS sentinels(key TEXT PRIMARY KEY, episode INTEGER NOT NULL)")
            identity = json.dumps([str(db_path), receiver, grace])
            previous = store.execute("SELECT identity FROM config").fetchone()
            if previous and previous[0] != identity:
                raise ValueError("State belongs to a different monitor configuration")
            store.execute("INSERT OR IGNORE INTO config VALUES(?)", (identity,))
            # A crash during a send has uncertain effects; never blindly resend.
            store.execute("UPDATE alerts SET state='uncertain' WHERE state='sending'")
            store.commit()
            report = snapshot(binary, str(db_path), grace)
            active = {}
            loops = {loop["id"]: loop for loop in report["loops"]}
            watchdog_unknown = report["status"] == "unknown" and not loops
            episode, unknown_active = store.execute(
                "SELECT episode,unknown_active FROM monitor WHERE id=1").fetchone()
            if watchdog_unknown:
                if not unknown_active:
                    episode += 1
                    store.execute("UPDATE monitor SET episode=?,unknown_active=1 WHERE id=1", (episode,))
                key = f"watchdog:unknown:{episode}"
                active[key] = {"key": key, "scope": "watchdog", "code": "unknown",
                               "level": "unknown", "detail": report["error"],
                               "checked_at": report["checked_at"]}
            elif unknown_active:
                store.execute("UPDATE monitor SET unknown_active=0 WHERE id=1")
            for loop in loops.values():
                for alert in loop["alerts"]:
                    key = sentinel_key(store, loop, alert)
                    active[key] = {
                        **alert, "key": key, "source_key": alert["key"],
                        "loop_id": loop["id"], "loop_name": loop["name"],
                        "revision": loop["version"], "checked_at": report["checked_at"],
                        "next_expected": loop["next_expected"],
                        "last_scheduled_id": (loop.get("last_scheduled") or {}).get("id"),
                        "last_execution_success": loop.get("last_execution_success"),
                        "last_verified_effect": None,
                    }
            for key, payload in active.items():
                store.execute("INSERT OR IGNORE INTO alerts VALUES(?,?,'pending',NULL)",
                              (key, json.dumps(payload)))
            store.commit()
            for key, raw, status, recovery in store.execute(
                    "SELECT key,payload,state,recovery FROM alerts").fetchall():
                payload = json.loads(raw)
                if key not in active:
                    loop = loops.get(payload.get("loop_id"))
                    evidence = None
                    if not recovery and payload.get("scope") == "watchdog" and not watchdog_unknown:
                        evidence = {"kind": "watchdog-readable", "checked_at": report["checked_at"],
                                    "verified_effect": None}
                    elif not recovery and loop and confirmed_recovery(payload, loop, grace):
                        receipt = loop["last_scheduled"]
                        evidence = {"kind": "scheduler-only", "receipt": receipt,
                                    "dry_run": receipt["status"] == "dry-run", "verified_effect": None}
                    if evidence:
                        # Definitely unsent alerts can be superseded by proved recovery.
                        # Uncertain delivery must remain held, even after recovery.
                        store.execute("UPDATE alerts SET recovery=?,state=CASE WHEN state='pending' "
                                      "THEN 'resolved-unsent' ELSE state END WHERE key=?",
                                      (json.dumps(evidence), key))
                        store.commit()
                        print("RECOVERY", key, evidence["kind"])
                    continue
                if status != "pending":
                    if status == "uncertain":
                        print("UNCERTAIN; reconcile receiver before retrying", key)
                    continue
                # Commit before sending: a process crash cannot create a blind duplicate.
                store.execute("UPDATE alerts SET state='sending' WHERE key=?", (key,))
                store.commit()
                connection = http.client.HTTPConnection("127.0.0.1", target.port, timeout=3)
                try:
                    try:
                        connection.connect()
                    except OSError:
                        # No HTTP request bytes were sent.
                        outcome = "pending"
                    else:
                        try:
                            connection.request("POST", "/alerts", body=raw.encode(),
                                               headers={"Content-Type": "application/json",
                                                        "Idempotency-Key": key})
                            response = connection.getresponse()
                            outcome = "delivered" if 200 <= response.status < 300 else "uncertain"
                        except (OSError, http.client.HTTPException):
                            outcome = "uncertain"
                finally:
                    connection.close()
                store.execute("UPDATE alerts SET state=? WHERE key=?", (outcome, key))
                store.commit()
                print(outcome.upper(), key)
            held = store.execute("SELECT count(*) FROM alerts WHERE state IN ('pending','uncertain')").fetchone()[0]
            return 2 if held or report["status"] == "unknown" else (1 if active else 0)

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--db", required=True)
    parser.add_argument("--state", required=True)
    parser.add_argument("--receiver", required=True)
    parser.add_argument("--grace-seconds", type=int, default=120)
    args = parser.parse_args()
    if args.grace_seconds < 0:
        parser.error("Grace must be nonnegative")
    return notify(args.binary, args.db, args.state, args.receiver, args.grace_seconds)

if __name__ == "__main__":
    raise SystemExit(main())
