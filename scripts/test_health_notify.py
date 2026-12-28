import importlib.util
from contextlib import closing
import json
from pathlib import Path
import socket
import sqlite3
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from unittest.mock import patch

MODULE = Path(__file__).resolve().parents[1] / "examples/health/notify.py"
SPEC = importlib.util.spec_from_file_location("health_notify", MODULE)
notify = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(notify)

def report(alert=True):
    return {"status": "attention" if alert else "no-alerts", "checked_at": 100,
            "loops": [{"id": "loop", "name": "Fixture", "version": 1, "enabled": True,
                       "trigger": "schedule", "state": "attention" if alert else "execution-receipt",
                       "next_expected": 90, "last_scheduled": {"id": "old"},
                       "last_execution_success": None,
                       "alerts": [{"key": "loop:overdue:90", "code": "overdue",
                                   "level": "attention", "detail": "Check scheduler."}] if alert else []}]}

class NotificationTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.db = str(Path(self.dir.name)/"app.sqlite")
        self.state = str(Path(self.dir.name)/"notify.sqlite")
        self.items = []

    def receiver(self, port=0, drop=False):
        items = self.items
        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass
            def do_POST(self):
                payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                items.append((payload, self.headers["Idempotency-Key"]))
                if drop:
                    self.connection.shutdown(socket.SHUT_RDWR)
                    self.connection.close()
                else:
                    self.send_response(204)
                    self.end_headers()
        server = HTTPServer(("127.0.0.1", port), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return server.server_port

    def run_adapter(self, port, data=None):
        with patch.object(notify, "snapshot", return_value=data or report()):
            return notify.notify("unused", self.db, self.state,
                                 f"http://127.0.0.1:{port}/alerts", 2)

    def row(self):
        with closing(sqlite3.connect(self.state)) as db:
            return db.execute("SELECT state,recovery FROM alerts").fetchone()

    def test_dedup_and_only_verified_recovery(self):
        port = self.receiver()
        self.assertEqual(self.run_adapter(port, report(False)), 0)
        self.assertEqual(self.items, [])
        self.assertEqual(self.run_adapter(port), 1)
        self.assertEqual(self.run_adapter(port), 1)
        self.assertEqual(len(self.items), 1)
        self.assertEqual(self.items[0][1], "loop:overdue:90")
        quiet = report(False)
        self.assertEqual(self.run_adapter(port, quiet), 0)
        self.assertIsNone(self.row()[1])  # disappearance alone is not recovery
        loop = quiet["loops"][0]
        loop["last_scheduled"] = {"id": "new", "version": 1, "source": "schedule",
                                  "scheduled_for": 101, "started": 101, "finished": 102,
                                  "status": "succeeded"}
        self.assertEqual(self.run_adapter(port, quiet), 0)
        self.assertEqual(json.loads(self.row()[1])["receipt"]["id"], "new")
        self.assertEqual(self.run_adapter(port, quiet), 0)
        self.assertEqual(len(self.items), 1)

    def test_definitely_not_sent_retries(self):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        self.assertEqual(self.run_adapter(port), 2)
        self.assertEqual(self.row()[0], "pending")
        self.receiver(port)
        self.assertEqual(self.run_adapter(port), 1)
        self.assertEqual(self.run_adapter(port), 1)
        self.assertEqual(len(self.items), 1)

    def test_uncertain_response_and_crash_never_resend(self):
        port = self.receiver(drop=True)
        self.assertEqual(self.run_adapter(port), 2)
        self.assertEqual(self.row()[0], "uncertain")
        self.assertEqual(self.run_adapter(port), 2)
        self.assertEqual(len(self.items), 1)
        with closing(sqlite3.connect(self.state)) as db:
            db.execute("UPDATE alerts SET state='sending'")
            db.commit()
        self.assertEqual(self.run_adapter(port), 2)
        self.assertEqual(self.row()[0], "uncertain")
        self.assertEqual(len(self.items), 1)

    def test_watchdog_unknown_episodes_are_distinct(self):
        port = self.receiver()
        unknown = {"status": "unknown", "checked_at": 100,
                   "error": "Database missing", "loops": []}
        self.assertEqual(self.run_adapter(port, unknown), 2)
        self.assertEqual(self.run_adapter(port, unknown), 2)
        self.assertEqual(len(self.items), 1)
        self.assertEqual(self.run_adapter(port, report(False)), 0)
        self.assertEqual(self.run_adapter(port, unknown), 2)
        self.assertEqual(self.run_adapter(port, unknown), 2)
        self.assertEqual(len(self.items), 2)
        self.assertNotEqual(self.items[0][1], self.items[1][1])

    def test_pending_recovery_resolves_only_definitely_unsent(self):
        with socket.socket() as connection:
            connection.bind(("127.0.0.1", 0))
            port = connection.getsockname()[1]
        self.assertEqual(self.run_adapter(port), 2)
        self.assertEqual(self.row()[0], "pending")
        quiet = report(False)
        receipt = {"id": "new", "version": 1, "source": "schedule",
                   "scheduled_for": 101, "started": 101, "finished": 102,
                   "status": "succeeded"}
        quiet["loops"][0]["last_scheduled"] = receipt
        self.assertEqual(self.run_adapter(port, quiet), 0)
        self.assertEqual(self.row()[0], "resolved-unsent")
        self.assertEqual(json.loads(self.row()[1])["verified_effect"], None)
        self.assertEqual(self.items, [])
        with closing(sqlite3.connect(self.state)) as db:
            db.execute("UPDATE alerts SET state='uncertain',recovery=NULL")
            db.commit()
        self.assertEqual(self.run_adapter(port, quiet), 2)
        self.assertEqual(self.row()[0], "uncertain")

    def test_recovery_is_scheduler_only_and_same_revision(self):
        old = {"code": "overdue", "revision": 1, "checked_at": 100,
               "last_scheduled_id": "old"}
        loop = report(False)["loops"][0]
        loop["last_scheduled"] = {"id": "new", "version": 2, "source": "schedule",
                                  "scheduled_for": 101, "started": 101,
                                  "finished": 102, "status": "succeeded"}
        loop["version"] = 2
        self.assertFalse(notify.confirmed_recovery(old, loop, 2))
        loop["version"] = loop["last_scheduled"]["version"] = 1
        loop["last_scheduled"]["status"] = "dry-run"
        loop["state"] = "dry-run-receipt"
        self.assertTrue(notify.confirmed_recovery(old, loop, 2))
        old["code"] = "failed"
        self.assertFalse(notify.confirmed_recovery(old, loop, 2))

    def test_recurring_sentinel_preserves_real_receipt_keys(self):
        port = self.receiver()
        fault = report()
        fault["loops"][0]["alerts"][0].update(
            key="loop:missing-next-expected:current", code="missing-next-expected", level="unknown")
        fault["status"] = "unknown"
        self.assertEqual(self.run_adapter(port, fault), 2)
        self.assertEqual(self.run_adapter(port, fault), 2)
        self.assertEqual(len(self.items), 1)
        quiet = report(False)
        quiet["loops"][0]["last_scheduled"] = {
            "id": "new", "version": 1, "source": "schedule", "scheduled_for": 101,
            "started": 101, "finished": 102, "status": "succeeded"}
        self.assertEqual(self.run_adapter(port, quiet), 0)
        self.assertEqual(self.run_adapter(port, fault), 2)
        self.assertEqual(self.run_adapter(port, fault), 2)
        self.assertEqual(len(self.items), 2)
        self.assertNotEqual(self.items[0][1], self.items[1][1])
        self.assertEqual(self.items[0][1], "loop:missing-next-expected:current")
        # The same concrete receipt/occurrence is not a new event.
        normal = report()
        self.assertEqual(self.run_adapter(port, normal), 1)
        self.assertEqual(self.run_adapter(port, quiet), 0)
        self.assertEqual(self.run_adapter(port, normal), 1)
        self.assertEqual(len(self.items), 3)
        self.assertEqual(self.items[-1][1], "loop:overdue:90")

    def test_malformed_watchdog_report_is_unknown(self):
        with patch.object(notify.subprocess, "run", return_value=notify.subprocess.CompletedProcess(
                [], 0, stdout=b'{"status":"no-alerts","checked_at":100}')):
            data = notify.snapshot("unused", self.db, 2)
            self.assertEqual(data["status"], "unknown")
            self.assertEqual(data["loops"], [])

    def test_destination_and_database_alias_rejected(self):
        with self.assertRaises(ValueError):
            notify.notify("unused", self.db, self.state, "http://example.test:80/alerts", 2)
        with self.assertRaises(ValueError):
            notify.notify("unused", self.db, self.db, "http://127.0.0.1:9000/alerts", 2)

if __name__ == "__main__":
    unittest.main()
