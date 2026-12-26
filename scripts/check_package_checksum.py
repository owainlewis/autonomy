"""Check the SHA-256 file accompanying one local unsigned candidate archive."""
import hashlib
from pathlib import Path
import sys


def verify(directory):
    archives = sorted(directory.glob("*.zip"))
    if len(archives) != 1:
        raise ValueError("expected exactly one candidate archive")
    archive = archives[0]
    expected = f"{hashlib.sha256(archive.read_bytes()).hexdigest()}  {archive.name}\n"
    if archive.with_suffix(".zip.sha256").read_text() != expected:
        raise ValueError("candidate checksum mismatch")


if __name__ == "__main__":
    try:
        verify(Path(sys.argv[1]))
    except (OSError, ValueError, IndexError) as exc:
        raise SystemExit(f"Package verification failed: {exc}") from None
    print("Archive SHA-256 verified")
