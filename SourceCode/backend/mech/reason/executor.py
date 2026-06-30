"""Tool execution layer for the reasoning agent.

Responsibilities the legacy agent's inline `_exec` didn't cover:

  * parallel  — a batch of independent native tool_calls runs concurrently on a
                small thread pool (file/shell/web tools are I/O-bound, so this
                is a real latency win when a model calls several at once).
  * retry     — transient-looking failures (timeouts, connection resets) get a
                bounded retry with exponential backoff before giving up.
  * jail      — every call is screened by reason.safety.Jail first.
  * tracing   — each execution appends a structured step for the UI.

Everything still returns a *string observation* (never raises) so the model can
read and recover from any failure, exactly like the old contract.
"""
import os
import time
from concurrent.futures import ThreadPoolExecutor

from ..tools import registry
from ..agent import _set_status, _clear_status
from .safety import Jail, JailError

# Substrings that mark an observation as worth retrying. Tool functions return
# their errors as "[error] ..." strings, so we sniff those rather than catching
# exceptions (registry.run never raises).
_TRANSIENT = ("timed out", "timeout", "temporarily", "connection reset",
              "connection refused", "reset by peer", "try again")


def _looks_transient(observation):
    low = observation.lower()
    if not low.startswith("[error]"):
        return False
    return any(token in low for token in _TRANSIENT)


# Tool names treated as read-only / side-effect-free. In 'safe' permission
# mode these run without prompting; everything else is gated. Matched as a
# prefix so families like read_file/read_pdf/list_dir all qualify.
_READONLY_PREFIXES = (
    "read_", "list_", "get_", "search", "glob", "grep", "hash_",
    "find_", "web_search", "web_fetch", "rag_",
)


def _is_readonly(name):
    n = (name or "").lower()
    return any(n.startswith(p) for p in _READONLY_PREFIXES)


class Executor:
    """Runs tool calls with a jail, a permission gate, retries, and parallelism."""

    def __init__(self, jail=None, max_retries=2, backoff=0.6, max_workers=4,
                 permission="allow"):
        self.jail = jail or Jail(enabled=False)
        self.max_retries = max(0, int(max_retries))
        self.backoff = float(backoff)
        self.max_workers = max(1, int(max_workers))
        # permission mode: 'allow' (run everything), 'safe' (run read-only,
        # block writes/shell), or 'deny' (block all tools). Set per-request.
        self.permission = permission or "allow"

    def _permission_block(self, name):
        """Return a refusal observation if this tool is gated, else None."""
        mode = self.permission
        if mode == "allow":
            return None
        if mode == "deny":
            return (f"[blocked] Tool '{name}' was not run: permissions are set to "
                    f"DENY (no tools may execute). Change the permissions toggle to "
                    f"allow tool use.")
        if mode == "safe":
            if _is_readonly(name):
                return None
            return (f"[blocked] Tool '{name}' was not run: permissions are set to "
                    f"SAFE, which allows only read-only tools and blocks ones that "
                    f"write, delete, or run commands. Switch permissions to ALLOW to "
                    f"run it.")
        return None

    # --- single call ------------------------------------------------------
    def run_one(self, name, args, steps):
        """Execute one tool with permission gate + jail + retry."""
        blocked = self._permission_block(name)
        if blocked is not None:
            self._trace(steps, name, args, blocked, attempts=0)
            return blocked
        try:
            self.jail.check_args(args)
        except JailError as e:
            obs = f"[error] blocked by path-jail: {e}"
            self._trace(steps, name, args, obs, attempts=0)
            return obs

        # Set live status for the renderer to poll
        file_info = ""
        for key in ("file_path", "path", "file", "filename"):
            if key in args and args[key]:
                file_info = os.path.basename(str(args[key]))
                break
        _set_status(f"Executing {name}...", tool=name, file=file_info)

        attempt = 0
        while True:
            obs = registry.run(name, args)
            if not _looks_transient(obs) or attempt >= self.max_retries:
                _clear_status()
                self._trace(steps, name, args, obs, attempts=attempt + 1)
                return obs
            time.sleep(self.backoff * (2 ** attempt))
            attempt += 1

    # --- a batch of independent calls ------------------------------------
    def run_batch(self, calls, steps):
        """Run several calls concurrently, preserving input order in the result.

        calls: [{"id", "name", "args"}]
        Returns: [{"id", "name", "observation"}] in the same order as `calls`.
        """
        if not calls:
            return []
        if len(calls) == 1:
            c = calls[0]
            obs = self.run_one(c["name"], c.get("args") or {}, steps)
            return [{"id": c["id"], "name": c["name"], "observation": obs}]

        results = [None] * len(calls)
        workers = min(self.max_workers, len(calls))
        with ThreadPoolExecutor(max_workers=workers) as pool:
            futures = {
                pool.submit(self.run_one, c["name"], c.get("args") or {}, steps): i
                for i, c in enumerate(calls)
            }
            for fut, i in futures.items():
                obs = fut.result()  # run_one never raises
                results[i] = {
                    "id": calls[i]["id"],
                    "name": calls[i]["name"],
                    "observation": obs,
                }
        return results

    # --- tracing ----------------------------------------------------------
    @staticmethod
    def _trace(steps, name, args, observation, attempts):
        steps.append({
            "tool": name,
            "args": args,
            "attempts": attempts,
            "result": observation[:500] + ("\u2026" if len(observation) > 500 else ""),
        })
