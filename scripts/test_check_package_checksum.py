import hashlib
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class ChecksumTest(unittest.TestCase):
    def test_bad_checksum_fails_even_with_optimization(self):
        checker = Path(__file__).with_name("check_package_checksum.py")
        with tempfile.TemporaryDirectory() as temp:
            archive = Path(temp) / "candidate.zip"
            archive.write_bytes(b"fixture")
            checksum = archive.with_suffix(".zip.sha256")
            checksum.write_text(f"{hashlib.sha256(archive.read_bytes()).hexdigest()}  {archive.name}\n")
            for flags in ([], ["-O"]):
                command = [sys.executable, *flags, str(checker), temp]
                self.assertEqual(subprocess.run(command, capture_output=True).returncode, 0)
            checksum.write_text("wrong checksum\n")
            for flags in ([], ["-O"]):
                self.assertNotEqual(subprocess.run([sys.executable, *flags, str(checker), temp], capture_output=True).returncode, 0)
