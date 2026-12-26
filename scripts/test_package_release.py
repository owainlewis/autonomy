import hashlib
import json
import re
from pathlib import Path
import tempfile
import unittest
import zipfile
from package_release import FILES, write_archive


class PackageTest(unittest.TestCase):
    def test_allowlist_and_reproducibility(self):
        with tempfile.TemporaryDirectory() as temp:
            first, second = Path(temp) / "a.zip", Path(temp) / "b.zip"
            for archive in (first, second):
                write_archive(archive, b"fixture", "v0.1.0", "a" * 40, "linux-amd64")
            self.assertEqual(first.read_bytes(), second.read_bytes())
            self.assertIn(hashlib.sha256(first.read_bytes()).hexdigest(), first.with_suffix(".zip.sha256").read_text())
            with zipfile.ZipFile(first) as archive:
                self.assertEqual(set(archive.namelist()), set(FILES) | {"autonomy", "manifest.json"})
                self.assertEqual(archive.getinfo("autonomy").external_attr >> 16, 0o100755)
                self.assertEqual(json.loads(archive.read("manifest.json"))["signing"], "unsigned")
                readme = archive.read("README.md").decode()
                links = re.findall(r'\[[^\]]+\]\(([^)]+)\)|src="([^"]+)"', readme)
                for link, image in links:
                    target = link or image
                    if "://" not in target and not target.startswith("#"):
                        self.assertIn(target.split("#", 1)[0], archive.namelist())
