#!/usr/bin/env python3
"""Print operator JSON for harmless standalone examples; never run commands."""
import json
from pathlib import Path

root = Path(__file__).resolve().parent / "synthetic"
config = {"executors": {
    name: {"path": str(root / script), "args": [], "dir": str(root),
           "timeout_seconds": 10, "environment": []}
    for name, script in [
        ("Synthetic success", "success.sh"),
        ("Synthetic failure", "failure.sh"),
        ("Synthetic stream", "stream.sh"),
    ]
}}
print(json.dumps(config, indent=2))
