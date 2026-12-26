import hashlib
import json
from pathlib import Path
import tempfile
import unittest
import zipfile

from package_release import TARGETS, write_archive
from verify_candidate import validate_identity, require_unused_version, verify_candidate


class CandidateTest(unittest.TestCase):
    version, revision = "v0.1.0-rc.1", "a" * 40

    def test_identity_requires_safe_version_and_full_sha(self):
        validate_identity(self.version, self.revision)
        for version, revision in [("v01.1.0", self.revision), ("v1.0.0/../../", self.revision),
                                  (self.version, "deadbeef"), (self.version, "A" * 40)]:
            with self.assertRaises(ValueError):
                validate_identity(version, revision)

    def test_version_immutable_even_if_existing_release_has_same_sha(self):
        require_unused_version(self.version, ["v0.0.1"], [])
        for tags, releases in [([self.version], []), ([], [self.version])]:
            with self.assertRaises(ValueError):
                require_unused_version(self.version, tags, releases)

    def test_complete_matrix_and_tamper_rejection(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            for target in TARGETS:
                write_archive(directory / f"autonomy-{self.version}-{target}.zip",
                              b"fixture", self.version, self.revision, target)
            self.assertTrue(verify_candidate(directory, self.version, self.revision))
            with self.assertRaises(ValueError):
                verify_candidate(directory, self.version, "b" * 40)
            archive_path = directory / f"autonomy-{self.version}-{TARGETS[0]}.zip"
            original = archive_path.read_bytes()
            archive_path.write_bytes(original + b"tampered")
            with self.assertRaises(ValueError):
                verify_candidate(directory, self.version, self.revision)
            archive_path.write_bytes(original)
            manifest = {"version": self.version, "revision": "b" * 40, "target": TARGETS[0],
                        "binary_sha256": hashlib.sha256(b"fixture").hexdigest(), "signing": "unsigned"}
            with zipfile.ZipFile(archive_path) as archive:
                payload = [(info, archive.read(info.filename)) for info in archive.infolist()]
            with zipfile.ZipFile(archive_path, "w") as archive:
                for info, data in payload:
                    archive.writestr(info, json.dumps(manifest).encode() if info.filename == "manifest.json" else data)
            archive_path.with_suffix(".zip.sha256").write_text(f"{hashlib.sha256(archive_path.read_bytes()).hexdigest()}  {archive_path.name}\n")
            with self.assertRaises(ValueError):
                verify_candidate(directory, self.version, self.revision)
            archive_path.write_bytes(original)
            with zipfile.ZipFile(archive_path) as archive:
                payload = [(info, archive.read(info.filename)) for info in archive.infolist()]
            with zipfile.ZipFile(archive_path, "w") as archive:
                for info, data in payload:
                    archive.writestr(info, b"modified source" if info.filename == "README.md" else data)
            archive_path.with_suffix(".zip.sha256").write_text(f"{hashlib.sha256(archive_path.read_bytes()).hexdigest()}  {archive_path.name}\n")
            with self.assertRaisesRegex(ValueError, "packaged source differs"):
                verify_candidate(directory, self.version, self.revision)
            archive_path.write_bytes(original)
            with zipfile.ZipFile(archive_path) as archive:
                payload = [(info, archive.read(info.filename)) for info in archive.infolist()]
            with zipfile.ZipFile(archive_path, "w") as archive:
                for info, data in payload:
                    if info.filename == "autonomy":
                        info.external_attr = 0o100644 << 16
                    archive.writestr(info, data)
            archive_path.with_suffix(".zip.sha256").write_text(f"{hashlib.sha256(archive_path.read_bytes()).hexdigest()}  {archive_path.name}\n")
            with self.assertRaisesRegex(ValueError, "file mode"):
                verify_candidate(directory, self.version, self.revision)
            archive_path.unlink()
            with self.assertRaises(ValueError):
                verify_candidate(directory, self.version, self.revision)
