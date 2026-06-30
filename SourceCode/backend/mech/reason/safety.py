"""Path-jail for tool execution.

The legacy agent let file/shell tools touch anything the process could reach.
This module gives the reasoning agent an opt-in root-jail: file paths are
resolved and checked against an allowed root, so a confused (or coaxed) model
can't read or clobber files outside the project.

It is intentionally small and stdlib-only. Enable it from config:

    "reason": {"jail": true, "root": "<abs path>"}

When disabled (the default for backwards-compat), guard() is a no-op so the new
agent behaves exactly like the old one unless the user opts into the guard.
"""
import os


class JailError(Exception):
    """Raised when a tool argument resolves to a path outside the jail root."""
    pass


# Tool-argument keys that carry a filesystem path. Any of these, when present
# in a tool's args, is resolved and bounds-checked against the jail root.
_PATH_KEYS = ("path", "file", "filepath", "src", "dst", "source", "destination")


class Jail:
    """A resolved root the tools are confined to. Disabled jails allow all."""

    def __init__(self, root=None, enabled=False):
        self.enabled = bool(enabled) and bool(root)
        self.root = os.path.abspath(root) if root else None

    @classmethod
    def from_config(cls, config):
        rc = (config or {}).get("reason", {}) or {}
        root = rc.get("root")
        if not root:
            # Fall back to MECH_ROOT (set by the Electron main process) so the
            # default jail, when enabled, is the project tree.
            root = os.environ.get("MECH_ROOT") or os.getcwd()
        return cls(root=root, enabled=rc.get("jail", False))

    def contains(self, path):
        """True if an absolute path lives at or under the jail root."""
        ap = os.path.abspath(path)
        try:
            common = os.path.commonpath([ap, self.root])
        except ValueError:
            # different drives on Windows -> definitely outside
            return False
        return common == self.root

    def check_args(self, args):
        """Validate every path-bearing arg. Raises JailError on the first escape.

        Returns the (possibly unchanged) args dict so callers can chain it.
        """
        if not self.enabled or not isinstance(args, dict):
            return args
        for key in _PATH_KEYS:
            val = args.get(key)
            if isinstance(val, str) and val and not self.contains(val):
                raise JailError(
                    f"path {val!r} is outside the allowed root {self.root!r}"
                )
        return args
