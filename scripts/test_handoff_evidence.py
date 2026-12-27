import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("handoff_evidence", Path("examples/agent/handoff_evidence.py"))
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class Session:
    def __init__(self, record):
        self.record = record
        self.claim = dict(record)
        self.writes = []

    def get(self, hid):
        return self.record if self.record["id"] == hid else None

    def owns_claim(self, claimed):
        return claimed == self.claim

    def resolve(self, hid, payload):
        self.writes.append((hid, payload))
        return {"id": hid, "status": payload["status"], "verified_effect": None}


class EvidenceTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.workspace = Path(self.temp.name)
        self.claim = {"id": "handoff1", "status": "claimed", "version": 2, "claimed_by": "agent1"}
        self.payload = {"request_id": "resolve-1", "expected_version": 2, "status": "held",
                        "verification_run_id": "run2", "evidence": "unknown effect\n" * 250}
        self.session = Session(dict(self.claim))
        self.rejected = m.RejectedResolution(self.session, "handoff1", self.payload)

    def test_compact_recovery_exact_identity_held(self):
        result = m.recover_oversized(self.session, self.claim, self.payload, self.rejected, self.workspace)
        self.assertEqual(result["status"], "held")
        self.assertIsNone(result["verified_effect"])
        self.assertEqual(len(self.session.writes), 1)
        compact = self.session.writes[0][1]
        self.assertEqual({k: v for k, v in compact.items() if k != "evidence"},
                         {k: v for k, v in self.payload.items() if k != "evidence"})
        self.assertLess(len(compact["evidence"].encode()), 2000)
        artifacts = list((self.workspace / "evidence").glob("*.txt"))
        self.assertEqual(len(artifacts), 1)
        self.assertEqual(artifacts[0].read_text(), self.payload["evidence"])
        self.assertIn(artifacts[0].stem, compact["evidence"])
        self.assertEqual(m.evidence_reference(self.workspace, self.payload["evidence"]), compact["evidence"])

    def test_no_retry_on_ambiguity_foreign_stale_or_changed_request(self):
        for rejection in (TimeoutError(), m.RejectedResolution(Session(self.claim), "handoff1", self.payload),
                          m.RejectedResolution(self.session, "handoff2", self.payload),
                          m.RejectedResolution(self.session, "handoff1", dict(self.payload, status="completed"))):
            with self.assertRaises(RuntimeError):
                m.recover_oversized(self.session, self.claim, self.payload, rejection, self.workspace)
        for changed in ({"version": 3}, {"claimed_by": "agent2"}, {"status": "completed"}):
            self.session.record = dict(self.claim, **changed)
            with self.assertRaises(RuntimeError):
                m.recover_oversized(self.session, self.claim, self.payload, self.rejected, self.workspace)
        self.session.record = dict(self.claim)
        self.session.claim = dict(self.claim, claimed_by="agent2")
        with self.assertRaises(RuntimeError):
            m.recover_oversized(self.session, self.claim, self.payload, self.rejected, self.workspace)
        self.assertEqual(self.session.writes, [])
        self.assertFalse((self.workspace / "evidence").exists())

    def test_existing_artifact_corruption_and_bound_fail_closed(self):
        m.evidence_reference(self.workspace, self.payload["evidence"])
        artifact = next((self.workspace / "evidence").glob("*.txt"))
        artifact.write_text("wrong")
        with self.assertRaises(ValueError):
            m.resolve_compact(self.session, self.claim, self.payload, self.workspace)
        with self.assertRaises(ValueError):
            m.evidence_reference(self.workspace, "x" * (m.MAX_EVIDENCE + 1))
        self.assertEqual(self.session.writes, [])
        self.assertEqual(artifact.read_text(), "wrong")
