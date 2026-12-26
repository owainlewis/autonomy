import concurrent.futures
import json
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / "examples/preflight/check.py"


class PreflightTest(unittest.TestCase):
    def test_change_restart_failure_and_concurrency(self):
        with tempfile.TemporaryDirectory() as temp:
            src, db = Path(temp) / "input.json", Path(temp) / "state.sqlite3"

            def event(revision, **other):
                src.write_text(json.dumps({"queue_revision": revision, **other}))

            def run():
                return subprocess.run([sys.executable, str(SCRIPT), str(src), str(db)],
                                      text=True, capture_output=True, timeout=10)

            def attempts():
                with sqlite3.connect(db) as connection:
                    return [row[0] for row in connection.execute("SELECT succeeded FROM attempts ORDER BY id")]

            def outcome(result):
                self.assertEqual(result.returncode, 0, result.stderr)
                prefix = "AUTONOMY_OUTCOME_JSON:"
                self.assertTrue(result.stdout.startswith(prefix))
                return json.loads(result.stdout[len(prefix):])["outcome"]

            event("A")
            self.assertEqual(outcome(run()), "completed")
            self.assertEqual(outcome(run()), "no change")  # fresh process, durable checkpoint
            event("A", irrelevant_timestamp=2)
            self.assertEqual(outcome(run()), "no change")
            self.assertEqual(attempts(), [1])
            event("B", simulate_failure=True)
            self.assertEqual(run().returncode, 7)
            self.assertEqual(attempts(), [1, 0])
            event("B")
            self.assertEqual(outcome(run()), "completed")  # explicit retry, not skipped
            event("C")
            with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
                outcomes = list(pool.map(lambda _: outcome(run()), range(8)))
            self.assertEqual(outcomes.count("completed"), 1)
            self.assertEqual(outcomes.count("no change"), 7)
            self.assertEqual(attempts(), [1, 0, 1, 1])
            src.write_text("invalid")
            self.assertEqual(run().returncode, 2)
            self.assertEqual(attempts(), [1, 0, 1, 1])


if __name__ == "__main__":
    unittest.main()
