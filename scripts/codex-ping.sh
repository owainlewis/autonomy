#!/bin/sh
# Fixed, synthetic connectivity check. Only operator-configured executable paths.
set -eu
test "$#" -eq 2 || { printf '%s\n' 'Expected absolute Codex and Python paths.' >&2; exit 2; }
case "$1:$2" in /*:/*) ;; *) printf '%s\n' 'Executable paths must be absolute.' >&2; exit 2;; esac
codex="$1"; python="$2"
script_dir="$(CDPATH= cd "$(dirname "$0")" && pwd)"
prompt="$(cat "$script_dir/prompts/codex-ping.txt")"
test -x "$codex" && test -x "$python" || { printf '%s\n' 'Required executable unavailable.' >&2; exit 2; }
work="$(mktemp -d "${TMPDIR:-/tmp}/autonomy-codex-ping.XXXXXXXX")"
cleanup(){ rm -f "$work/events.jsonl" "$work/result.txt" "$work/error.txt"; rmdir "$work" 2>/dev/null || true; }
trap cleanup EXIT HUP INT TERM
if ! "$codex" --no-daemon -a never exec --ignore-user-config --ephemeral --skip-git-repo-check -s read-only -C "$work" --disable shell_tool --disable unified_exec --disable plugins --disable skill_mcp_dependency_install -c 'web_search="disabled"' -c 'mcp_servers={}' --json -o "$work/result.txt" "$prompt" >"$work/events.jsonl" 2>"$work/error.txt"; then
  # No raw diagnostic output; it could include account/config details.
  if grep -Eiq 'operation not permitted|permission denied|sandbox' "$work/error.txt"; then printf '%s\n' 'Codex launch failed: local permission or sandbox error.' >&2; elif grep -Eiq 'unauth|login|authentication' "$work/error.txt"; then printf '%s\n' 'Codex launch failed: CLI authentication error.' >&2; elif grep -Eiq 'network|connection|timeout' "$work/error.txt"; then printf '%s\n' 'Codex launch failed: connection error.' >&2; else printf '%s\n' 'Codex invocation failed; check CLI availability.' >&2; fi; exit 1
fi
"$python" - "$work/events.jsonl" "$work/result.txt" <<'PY'
import json,sys
from pathlib import Path
for line in Path(sys.argv[1]).read_text().splitlines():
    try: event=json.loads(line)
    except json.JSONDecodeError: continue
    item=event.get("item",{})
    if item.get("type") in ("command_execution","mcp_tool_call","web_search","file_change","collab_tool_call"):
        print("Unexpected tool activity; ping rejected.",file=sys.stderr);sys.exit(1)
result=Path(sys.argv[2]).read_text().strip()
if result!="PONG":
    print("Unexpected ping response.",file=sys.stderr);sys.exit(1)
print("PONG")
PY
