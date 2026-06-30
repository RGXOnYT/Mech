"""Inline-directive tool backend for Mech.

This is an alternative to the JSON `TOOL:`/`TOOLS:` protocol. Instead of asking
the model to emit a strict JSON object that maps onto a registry function, the
model writes plain, named directives *inline in its prose*, and this backend
scans the WHOLE completion text for them, runs each one for real, and hands the
collected results back so the loop can continue.

Three directives are recognised (deliberately distinct markers so they never
collide with normal prose or the JSON protocol):

  Write / overwrite a file -- a block delimited by a start and end marker:

      @@FILE: relative/or/abs/path.ext
      ...full file content...
      @@END

  Read a file inline (content is fed back as an observation):

      @@VIEW: relative/or/abs/path.ext

  Run a shell command in the project working directory:

      @@SHELL: python build.py --release

Design notes:
  * Every directive resolves paths and the shell cwd through the same active
    project root the JSON tools use, so the project picker governs both.
  * Execution is delegated to the real registry tools (write_file / read_file /
    run_command) so behaviour, limits, and error strings stay identical to the
    rest of Mech -- this is purely a different *surface* over the same backend.
  * Nothing here raises: a failed directive becomes an observation string the
    model can read and recover from, matching the registry's contract.
  * Each executed directive appends a structured step for the UI trace.
"""
import os
import re

from ..tools import registry


def _resolve(path):
    """Resolve a directive path against the active project root.

    Absolute paths pass through unchanged; a relative path (or bare name) is
    joined onto the project the UI selected. This is done HERE, before
    delegating to the registry tools, so @@FILE, @@VIEW and @@SHELL all agree
    on one location -- the project dir the shell's cwd also uses. Without it a
    bare 'hello.py' would land next to the backend process instead of in the
    project, and a write could 'succeed' yet the file not be where the user
    (or a follow-up shell command) looks for it.
    """
    if not path:
        return path
    if os.path.isabs(path):
        return path
    try:
        from ..agent import _project_root
        return os.path.join(_project_root(), path)
    except Exception:
        return path

# --- directive grammar -------------------------------------------------------
# A write block: "@@FILE: <path>\n<body>\n@@END". Non-greedy body, DOTALL so it
# spans newlines. The path is everything up to the first line break.
_WRITE_RE = re.compile(r"@@FILE:[ \t]*([^\r\n]+?)[ \t]*\r?\n(.*?)\r?\n@@END",
                       re.DOTALL)
# A read directive and a shell directive are each a single line.
_VIEW_RE = re.compile(r"@@VIEW:[ \t]*([^\r\n]+)")
_SHELL_RE = re.compile(r"@@SHELL:[ \t]*([^\r\n]+)")

# Quick membership test so the agent can skip all the regex work when the
# completion plainly contains no directive at all.
_ANY_RE = re.compile(r"@@(?:FILE|VIEW|SHELL):")

# How the directive surface is described to the model. Appended to the system
# prompt INSTEAD of the JSON tool protocol when directive mode is active.
PROTOCOL_TEXT = (
    "\n\n# Acting on the machine -- write these directives inline\n\n"
    "You do real work by writing directives directly in your reply. Each one"
    " runs FOR REAL on the user's machine the moment you write it, and you get"
    " the real result back before you continue. Plain prose changes nothing --"
    " only a directive does. Never just describe what you would do; emit the"
    " directive and do it.\n\n"
    "Write or overwrite a file (the body is the entire file content):\n"
    "  @@FILE: path/to/file.ext\n"
    "  <full file content here>\n"
    "  @@END\n\n"
    "Read an existing file (its content comes back to you):\n"
    "  @@VIEW: path/to/file.ext\n\n"
    "Run a shell command in the project directory (its output comes back):\n"
    "  @@SHELL: <command line>\n\n"
    "Use as many directives in one reply as you need; they run top to bottom."
    " Do NOT wrap directives in markdown code fences -- write them as plain"
    " lines. Paths may be absolute or relative to the project directory. After"
    " your directives run you'll receive their results; keep going until the"
    " task is done, then give a normal final answer with no directives."
)


def contains_directive(text):
    """True if `text` has at least one recognised directive."""
    return bool(text) and bool(_ANY_RE.search(text))


def _trace(steps, tool, args, observation):
    if steps is None:
        return
    steps.append({
        "tool": tool,
        "args": args,
        "result": observation[:500] + ("\u2026" if len(observation) > 500 else ""),
    })


def _run_writes(text, steps, gate=None):
    """Execute every @@FILE..@@END block. Returns a list of observation strings."""
    out = []
    for path, body in _WRITE_RE.findall(text):
        path = path.strip()
        full = _resolve(path)
        args = {"path": full, "content": body}
        blocked = gate("write_file") if gate else None
        if blocked:
            _trace(steps, "write_file", {"path": path}, blocked)
            out.append(f"WRITE {path}: {blocked}")
            continue
        obs = registry.run("write_file", args)
        _trace(steps, "write_file", {"path": path, "bytes": len(body)}, obs)
        out.append(f"WRITE {path}: {obs}")
    return out


def _run_views(text, steps, gate=None):
    """Execute every @@VIEW directive. Returns a list of observation strings."""
    out = []
    for path in _VIEW_RE.findall(text):
        path = path.strip()
        full = _resolve(path)
        blocked = gate("read_file") if gate else None
        if blocked:
            _trace(steps, "read_file", {"path": path}, blocked)
            out.append(f"VIEW {path}: {blocked}")
            continue
        obs = registry.run("read_file", {"path": full})
        _trace(steps, "read_file", {"path": path}, obs)
        out.append(f"--- VIEW {path} ---\n{obs}\n--- end {path} ---")
    return out


def _run_shells(text, steps, gate=None):
    """Execute every @@SHELL directive. Returns a list of observation strings."""
    out = []
    for cmd in _SHELL_RE.findall(text):
        cmd = cmd.strip()
        blocked = gate("run_command") if gate else None
        if blocked:
            _trace(steps, "run_command", {"command": cmd}, blocked)
            out.append(f"SHELL `{cmd}`: {blocked}")
            continue
        obs = registry.run("run_command", {"command": cmd})
        _trace(steps, "run_command", {"command": cmd}, obs)
        out.append(f"--- SHELL `{cmd}` ---\n{obs}\n--- end ---")
    return out


def execute(text, steps=None, gate=None):
    """Scan a completion for directives, run them all, and collect observations.

    text  : the model's full reply text.
    steps : optional list to append UI trace entries to (mutated in place).
    gate  : optional callable(tool_name) -> blocked_message_or_None, used to
            enforce permission modes (safe/deny). When it returns a string the
            directive is skipped and that string becomes the observation.

    Returns (ran, feedback):
      ran      -- True if at least one directive was found and processed.
      feedback -- the combined observation text to feed back to the model, or
                  None when nothing ran.

    Writes run first (so a subsequent VIEW/SHELL sees the new file), then reads,
    then shell commands -- the same useful ordering agentplayground used.
    """
    if not contains_directive(text):
        return False, None
    chunks = []
    chunks += _run_writes(text, steps, gate)
    chunks += _run_views(text, steps, gate)
    chunks += _run_shells(text, steps, gate)
    if not chunks:
        return False, None
    return True, "\n\n".join(chunks)
