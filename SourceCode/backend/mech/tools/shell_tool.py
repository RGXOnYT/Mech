"""Shell tool: run a command and capture output."""
import os
import subprocess
from .registry import register


def _cwd():
    """Working directory for shell commands: the active project root.

    Resolves through the agent's per-turn project root (the UI's project
    picker) so a command like `dir` or `ls` runs inside the chosen project,
    not wherever the backend process was launched. Late import avoids a
    circular import at module load.
    """
    try:
        from ..agent import _project_root
        root = _project_root()
        if root and os.path.isdir(root):
            return root
    except Exception:
        pass
    return os.getcwd()


@register(
    "run_command", "Run a shell command and return stdout+stderr.",
    {"command": "the command line to execute"},
    schema={
        "command": {"type": "string", "description": "command line to run"},
        "timeout": {"type": "integer", "description": "seconds before abort (default 60)"},
    },
    required=["command"],
)
def run_command(command, timeout=60):
    try:
        timeout = int(timeout)
    except (TypeError, ValueError):
        timeout = 60
    try:
        proc = subprocess.run(
            command, shell=True, capture_output=True, text=True, timeout=timeout,
            cwd=_cwd(),
        )
        out = (proc.stdout or "") + (proc.stderr or "")
        out = out.strip() or f"(exit {proc.returncode}, no output)"
        if len(out) > 12000:
            out = out[:12000] + "\n…[truncated]"
        return out
    except subprocess.TimeoutExpired:
        return f"[error] command timed out after {timeout}s"
