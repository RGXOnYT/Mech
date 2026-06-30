"""Power tools — the capabilities the legacy tool set was missing.

  glob_files   — find files by glob pattern (recursive).
  list_dir     — proper directory listing (dirs marked, sizes shown).
  grep_search  — regex search across files, with file/line/match output.
  multi_edit   — apply several find/replace edits to one file atomically.
  run_python   — execute a short Python snippet and capture its output.

Stdlib only, same @register contract as the other tool modules, so they show
up automatically in both native and text-protocol modes.
"""
import glob
import io
import os
import re
import contextlib
import subprocess
import sys

from .registry import register
from .file_tools import _resolve

_MAX = 16000


def _cap(text):
    return text if len(text) <= _MAX else text[:_MAX] + "\n\u2026[truncated]"


@register(
    "glob_files", "Find files matching a glob pattern (recursive with **).",
    {"pattern": "e.g. '**/*.py'", "path": "base directory (default '.')"},
    schema={
        "pattern": {"type": "string", "description": "glob pattern, ** for recursive"},
        "path": {"type": "string", "description": "base directory (default '.')"},
    },
    required=["pattern"],
)
def glob_files(pattern, path="."):
    base = _resolve(path) if path else _resolve(".")
    full = os.path.join(base, pattern)
    hits = sorted(glob.glob(full, recursive=True))
    if not hits:
        return f"(no files match {pattern!r} under {base})"
    return _cap("\n".join(hits))


@register(
    "grep_search",
    "Search for a regex across files and return matching file:line: text.",
    {"pattern": "regex to search for", "path": "base dir (default '.')",
     "glob": "filter files, e.g. '*.py'"},
    schema={
        "pattern": {"type": "string", "description": "regex pattern"},
        "path": {"type": "string", "description": "base directory (default '.')"},
        "glob": {"type": "string", "description": "filename filter glob (default '*')"},
        "ignore_case": {"type": "boolean", "description": "case-insensitive (default false)"},
    },
    required=["pattern"],
)
def grep_search(pattern, path=".", glob="*", ignore_case=False):
    try:
        rx = re.compile(pattern, re.IGNORECASE if ignore_case else 0)
    except re.error as e:
        return f"[error] bad regex {pattern!r}: {e}"
    base = _resolve(path) if path else _resolve(".")
    matches = []
    for root, _dirs, files in os.walk(base):
        # skip the usual noise
        _dirs[:] = [d for d in _dirs if d not in ("node_modules", ".git", "__pycache__")]
        for fn in files:
            if glob and glob != "*" and not _fnmatch(fn, glob):
                continue
            fpath = os.path.join(root, fn)
            try:
                with open(fpath, "r", encoding="utf-8", errors="replace") as f:
                    for n, line in enumerate(f, 1):
                        if rx.search(line):
                            rel = os.path.relpath(fpath, base)
                            matches.append(f"{rel}:{n}: {line.rstrip()}")
                            if len(matches) >= 200:
                                matches.append("\u2026 (200-match cap reached)")
                                return _cap("\n".join(matches))
            except (OSError, UnicodeError):
                continue
    return _cap("\n".join(matches)) if matches else f"(no matches for {pattern!r})"


def _fnmatch(name, pat):
    import fnmatch
    return fnmatch.fnmatch(name, pat)


@register(
    "multi_edit",
    "Apply several exact find/replace edits to ONE file in order; all must "
    "match or none are applied (atomic).",
    {"path": "file to edit", "edits": "list of {old, new} objects"},
    schema={
        "path": {"type": "string", "description": "file path to edit"},
        "edits": {
            "type": "array",
            "description": "ordered edits; each {old, new}",
            "items": {
                "type": "object",
                "properties": {
                    "old": {"type": "string"},
                    "new": {"type": "string"},
                },
                "required": ["old", "new"],
            },
        },
    },
    required=["path", "edits"],
)
def multi_edit(path, edits):
    if not isinstance(edits, list) or not edits:
        return "[error] 'edits' must be a non-empty list of {old, new} objects."
    path = _resolve(path)
    with open(path, "r", encoding="utf-8", errors="replace") as f:
        data = f.read()
    # dry-run validation pass first so the write is atomic
    working = data
    for i, e in enumerate(edits):
        old = e.get("old")
        if old is None or e.get("new") is None:
            return f"[error] edit #{i + 1} needs both 'old' and 'new'."
        cnt = working.count(old)
        if cnt == 0:
            return f"[error] edit #{i + 1}: old text not found; no changes made."
        if cnt > 1:
            return (f"[error] edit #{i + 1}: old text appears {cnt} times; make it "
                    f"unique with more context. No changes made.")
        working = working.replace(old, e["new"], 1)
    with open(path, "w", encoding="utf-8") as f:
        f.write(working)
    return f"applied {len(edits)} edit(s) to {path}"


@register(
    "run_python",
    "Run a short Python snippet in a subprocess and capture stdout/stderr.",
    {"code": "the Python source to run"},
    schema={
        "code": {"type": "string", "description": "Python source to execute"},
        "timeout": {"type": "integer", "description": "seconds before abort (default 30)"},
    },
    required=["code"],
)
def run_python(code, timeout=30):
    try:
        timeout = int(timeout)
    except (TypeError, ValueError):
        timeout = 30
    try:
        proc = subprocess.run(
            [sys.executable, "-c", code],
            capture_output=True, text=True, timeout=timeout,
        )
        out = (proc.stdout or "") + (proc.stderr or "")
        return _cap(out.strip() or f"(exit {proc.returncode}, no output)")
    except subprocess.TimeoutExpired:
        return f"[error] python snippet timed out after {timeout}s"
    except Exception as e:
        return f"[error] run_python failed: {type(e).__name__}: {e}"
