"""Check embedded JavaScript without a frontend build."""
import re
import subprocess
import tempfile
from pathlib import Path

for page in ("index.html", "auth.html"):
    scripts = re.findall(r"<script\b[^>]*>(.*?)</script>", Path(page).read_text(), re.S)
    assert scripts, f"no scripts found in {page}"
    for script in scripts:
        with tempfile.NamedTemporaryFile(suffix=".js", mode="w") as temp:
            temp.write(script)
            temp.flush()
            subprocess.run(["node", "--check", temp.name], check=True)
