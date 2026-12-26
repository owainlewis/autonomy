"""Verify a complete release candidate without modifying tags or releases."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import zipfile

from package_release import FILES, ROOT, TARGETS


def validate_identity(version, revision):
    if not re.fullmatch(r"v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)*)?", version):
        raise ValueError("expected a version vMAJOR.MINOR.PATCH with optional prerelease")
    if not re.fullmatch(r"[a-f0-9]{40}", revision):
        raise ValueError("expected full lowercase source commit SHA")


def require_unused_version(version, existing_tags, existing_releases):
    if version in existing_tags or version in existing_releases:
        raise ValueError("release version already exists; do not overwrite or move a tag")


def verify_candidate(directory, version, revision):
    validate_identity(version, revision)
    expected = {f"autonomy-{version}-{target}.zip{suffix}" for target in TARGETS for suffix in ("", ".sha256")}
    entries = {p.name for p in directory.iterdir()}
    if entries != expected:
        raise ValueError("candidate must contain exactly four archives and their checksum files")
    for target in TARGETS:
        archive_path = directory / f"autonomy-{version}-{target}.zip"
        digest = hashlib.sha256(archive_path.read_bytes()).hexdigest()
        checksum = archive_path.with_suffix(".zip.sha256").read_text()
        if checksum != f"{digest}  {archive_path.name}\n":
            raise ValueError(f"checksum mismatch for {target}")
        with zipfile.ZipFile(archive_path) as archive:
            names = archive.namelist()
            if len(names) != len(set(names)) or set(names) != set(FILES) | {"autonomy", "manifest.json"}:
                raise ValueError(f"unexpected or duplicate archive entry for {target}")
            for name in names:
                expected_mode = 0o100755 if name == "autonomy" or name.endswith(".sh") else 0o100644
                if archive.getinfo(name).external_attr >> 16 != expected_mode:
                    raise ValueError(f"unexpected archive file mode for {target}: {name}")
                if name in FILES and archive.read(name) != (ROOT / name).read_bytes():
                    raise ValueError(f"packaged source differs from reviewed checkout for {target}: {name}")
            manifest = json.loads(archive.read("manifest.json"))
            expected_manifest = {"version": version, "revision": revision, "target": target,
                                 "binary_sha256": hashlib.sha256(archive.read("autonomy")).hexdigest(),
                                 "signing": "unsigned"}
            if manifest != expected_manifest:
                raise ValueError(f"manifest mismatch for {target}")
    return True


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    parser.add_argument("--revision", required=True)
    parser.add_argument("--directory", type=Path)
    parser.add_argument("--tags", type=Path, help="JSON array of remotely observed tag names")
    parser.add_argument("--releases", type=Path, help="JSON array of remotely observed release tag names")
    args = parser.parse_args()
    validate_identity(args.version, args.revision)
    if args.tags is not None or args.releases is not None:
        if args.tags is None or args.releases is None:
            parser.error("provide both complete tag and release lists")
        require_unused_version(args.version, json.loads(args.tags.read_text()), json.loads(args.releases.read_text()))
    if args.directory:
        verify_candidate(args.directory, args.version, args.revision)
    print(f"Candidate gate passed: {args.version} {args.revision}")


if __name__ == "__main__":
    main()
