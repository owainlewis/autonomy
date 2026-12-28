"""Build an unsigned, local release candidate; never publishes or tags."""
import argparse
import hashlib
import json
from pathlib import Path
import os
import re
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
TARGETS = ("linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64")
FILES = ("README.md", "LICENSE", "THIRD_PARTY_NOTICES.md", "config.example.json",
         "vision.md", "CONTRIBUTING.md", "SECURITY.md", "assets/autonomy.svg",
         "docs/operating.md", "docs/releasing.md", "docs/health.md", "docs/dependency-inventory.json",
         "docs/quickstart.md", "docs/missions.md", "docs/agent-api.md", "docs/agent-cli.md",
         "examples/README.md", "examples/configure.py", "examples/agent/README.md",
         "examples/agent/handoff_evidence.py",
         "examples/system.proposed.yaml", "examples/synthetic/success.sh",
         "examples/synthetic/failure.sh", "examples/synthetic/stream.sh",
         "scripts/codex-ping.sh", "scripts/prompts/codex-ping.txt")


def write_archive(output, binary, version, revision, target):
    manifest = {"version": version, "revision": revision, "target": target,
                "binary_sha256": hashlib.sha256(binary).hexdigest(),
                "signing": "unsigned"}
    entries = {"autonomy": binary, **{name: (ROOT / name).read_bytes() for name in FILES},
               "manifest.json": (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode()}
    with zipfile.ZipFile(output, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as archive:
        for name, data in sorted(entries.items()):
            info = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            executable = name == "autonomy" or name.endswith(".sh")
            info.create_system = 3
            info.external_attr = ((0o100755 if executable else 0o100644) << 16)
            archive.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
    checksum = hashlib.sha256(output.read_bytes()).hexdigest()
    output.with_suffix(".zip.sha256").write_text(f"{checksum}  {output.name}\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    parser.add_argument("--target", choices=TARGETS, required=True)
    parser.add_argument("--output", type=Path, default=ROOT / "dist")
    args = parser.parse_args()
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?", args.version):
        parser.error("version must be vMAJOR.MINOR.PATCH, optionally with prerelease suffix")
    if subprocess.check_output(["git", "status", "--porcelain"], cwd=ROOT).strip():
        parser.error("release candidate requires a clean tracked and untracked worktree")
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    target_os, target_arch = args.target.split("-")
    args.output.mkdir(parents=True, exist_ok=True)
    output = args.output / f"autonomy-{args.version}-{args.target}.zip"
    with tempfile.TemporaryDirectory() as temp:
        binary = Path(temp) / "autonomy"
        subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-ldflags",
                        "-s -w -buildid=", "-o", str(binary), "."], cwd=ROOT, check=True,
                       env={**os.environ, "CGO_ENABLED": "0", "GOOS": target_os,
                            "GOARCH": target_arch})
        write_archive(output, binary.read_bytes(), args.version, revision, args.target)
    print(output)


if __name__ == "__main__":
    main()
