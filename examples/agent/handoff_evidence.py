"""Optional scoped CLI adapter. Evidence remains in a private mission workspace.

No model calls, job dispatch, token persistence, or automatic transport retries.
"""
import hashlib
import json
import os
from pathlib import Path
import stat
import subprocess
import tempfile

MAX_EVIDENCE = 8 * 1024 * 1024
REJECTED = "agent API HTTP 400; inspect mission before retrying mutation"


class RejectedResolution(Exception):
    def __init__(self, session, handoff_id, payload):
        super().__init__("Resolution positively rejected (HTTP 400)")
        self.session = session
        self.handoff_id = handoff_id
        # Bind the rejection to precisely the attempted metadata, not a later request.
        self.digest = hashlib.sha256(json.dumps(payload, sort_keys=True).encode()).hexdigest()


class AgentCLI:
    def __init__(self, binary, url, token):
        self.binary = str(Path(binary).resolve(strict=True))
        self._env = {"AUTONOMY_URL": url, "AUTONOMY_AGENT_TOKEN": token}
        self._claims = {}

    def _call(self, *args, payload=None):
        result = subprocess.run([self.binary, "agent", "handoff", *args],
                                input=None if payload is None else json.dumps(payload),
                                text=True, capture_output=True, env=self._env, timeout=15)
        if result.returncode:
            if args[0] == "resolve" and result.stderr.strip() == REJECTED:
                raise RejectedResolution(self, args[1], payload)
            raise RuntimeError("CLI request failed; inspect state, do not retry automatically")
        return json.loads(result.stdout)

    def get(self, handoff_id):
        return next((row for row in self._call("list") if row["id"] == handoff_id), None)

    def claim(self, handoff_id, payload):
        result = self._call("claim", handoff_id, payload=payload)
        if result["id"] == handoff_id and result["status"] == "claimed":
            # Record only an acknowledged exact claim made with this scoped session.
            self._claims[handoff_id] = json.dumps(result, sort_keys=True)
        return result

    def owns_claim(self, claimed):
        return self._claims.get(claimed["id"]) == json.dumps(claimed, sort_keys=True)

    def resolve(self, handoff_id, payload):
        return self._call("resolve", handoff_id, payload=payload)


def evidence_reference(workspace, evidence):
    """Return a content-addressed local reference. Workspace must be private and trusted."""
    data = evidence.encode("utf-8")
    if not data or len(data) > MAX_EVIDENCE:
        raise ValueError("Evidence must be 1 byte–8 MiB; split larger artifacts explicitly")
    digest = hashlib.sha256(data).hexdigest()
    workspace = Path(workspace)
    for directory in (workspace, workspace / "evidence"):
        if directory != workspace:
            directory.mkdir(mode=0o700, exist_ok=True)
        info = directory.lstat()
        if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
            raise ValueError("Workspace and evidence directory must be private owned directories")
    directory = workspace / "evidence"
    # Ensure the new evidence directory entry itself is durable.
    workspace_fd = os.open(workspace, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(workspace_fd)
    finally:
        os.close(workspace_fd)
    name = digest + ".txt"
    target = directory / name
    # Publish completed bytes atomically; never overwrite even a malformed existing artifact.
    fd, tmp = tempfile.mkstemp(dir=directory, prefix=".evidence-")
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
        try:
            os.link(tmp, target, follow_symlinks=False)
        except FileExistsError:
            pass
    finally:
        os.unlink(tmp)
    directory_fd = os.open(directory, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(directory_fd)
    finally:
        os.close(directory_fd)
    fd = os.open(target, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as f:
        info = os.fstat(f.fileno())
        if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid()
                or info.st_mode & 0o077 or info.st_size != len(data)
                or f.read(len(data) + 1) != data):
            raise ValueError("Existing evidence artifact does not match exact private bytes")
    return f"Local artifact evidence/{name}; SHA256 {digest}; {len(data)} bytes. Reported evidence, not independent proof of an effect."


def resolve_compact(session, claimed, payload, workspace):
    """Submit one compact resolution only if the exact claim remains unchanged."""
    if (claimed["status"] != "claimed" or not session.owns_claim(claimed)
            or payload["expected_version"] != claimed["version"]
            or session.get(claimed["id"]) != claimed):
        raise RuntimeError("Claim changed or is unavailable; stop and inspect")
    compact = dict(payload, evidence=evidence_reference(workspace, payload["evidence"]))
    # No retry here, including lost responses. The caller must reconcile separately.
    return session.resolve(claimed["id"], compact)


def recover_oversized(session, claimed, payload, rejection, workspace):
    """After a positively rejected oversized attempt, preserve identity and retry metadata once."""
    digest = hashlib.sha256(json.dumps(payload, sort_keys=True).encode()).hexdigest()
    if (not isinstance(rejection, RejectedResolution) or rejection.session is not session
            or rejection.handoff_id != claimed["id"] or rejection.digest != digest
            or len(payload["evidence"].encode("utf-8")) <= 2000):
        raise RuntimeError("No matching positively rejected oversized write; stop and inspect")
    return resolve_compact(session, claimed, payload, workspace)
