#!/usr/bin/env python3
"""Local synthetic changed-input preflight, not a model or external action."""
import argparse
import hashlib
import json
from pathlib import Path
import sqlite3
import sys


def receipt(outcome, evidence, next_action):
    print("AUTONOMY_OUTCOME_JSON:" + json.dumps({
        "outcome": outcome, "evidence": evidence, "next_action": next_action,
    }), flush=True)


def check(source, database):
    # Serialize multiple invocations, even across distinct loop IDs/processes.
    with sqlite3.connect(database, timeout=2) as db:
        db.execute("BEGIN IMMEDIATE")
        db.execute("CREATE TABLE IF NOT EXISTS checkpoint (id INTEGER PRIMARY KEY, fingerprint TEXT NOT NULL)")
        db.execute("CREATE TABLE IF NOT EXISTS attempts (id INTEGER PRIMARY KEY, succeeded INTEGER NOT NULL)")
        with source.open("rb") as stream:
            data = stream.read(65537)
        if len(data) > 65536:
            raise ValueError("input too large")
        event = json.loads(data)
        if not isinstance(event, dict) or not isinstance(event.get("queue_revision"), str) or not event["queue_revision"]:
            raise ValueError("expected nonempty queue_revision")
        failure = event.get("simulate_failure", False)
        if not isinstance(failure, bool):
            raise ValueError("simulate_failure must be boolean")
        fingerprint = hashlib.sha256(event["queue_revision"].encode()).hexdigest()
        previous = db.execute("SELECT fingerprint FROM checkpoint WHERE id=1").fetchone()
        if previous == (fingerprint,):
            result = ("no change", "same relevant input; zero simulated agent calls", "wait for change")
        else:
            # Fake expensive work: record one attempt, never invoke a model.
            db.execute("INSERT INTO attempts(succeeded) VALUES (?)", (not failure,))
            if failure:
                result = None
            else:
                db.execute("INSERT OR REPLACE INTO checkpoint VALUES (1, ?)", (fingerprint,))
                result = ("completed", "changed input; one simulated agent call", "wait for change")
    # Emit only after durable commit. Don't log input, raw fingerprint or paths.
    if result is None:
        print("Simulated agent failed; checkpoint unchanged. Review before retry.", file=sys.stderr)
        return 7
    receipt(*result)
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input", type=Path)
    parser.add_argument("state", type=Path)
    args = parser.parse_args()
    try:
        return check(args.input, args.state)
    except (OSError, sqlite3.Error, ValueError, UnicodeError):
        print("Preflight input/state unavailable or invalid; no automatic retry.", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
