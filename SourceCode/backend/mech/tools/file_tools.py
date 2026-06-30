"""File tools: read, write, append, list. Typed schemas for native calling."""
import os, glob
from .registry import register

_MAX = 20000


def _resolve(path):
    """Resolve a path against the active project root.

    Absolute paths are honoured verbatim. A relative path (or a bare name) is
    joined onto the project root the UI selected, so 'src/x.py' or '1/pkg' land
    inside the chosen project instead of wherever the backend process happens to
    be running. This is what makes the project picker actually take effect for
    file tools.
    """
    if not path:
        return path
    if os.path.isabs(path):
        return path
    # late import avoids a circular import at module load
    from ..agent import _project_root
    return os.path.join(_project_root(), path)


@register(
    "read_file", "Read a UTF-8 text file and return its contents.",
    {"path": "absolute or relative file path"},
    schema={"path": {"type": "string", "description": "file path to read"}},
)
def read_file(path):
    path = _resolve(path)
    with open(path, "r", encoding="utf-8", errors="replace") as f:
        data = f.read()
    if len(data) > _MAX:
        data = data[:_MAX] + "\n…[truncated]"
    return data


@register(
    "write_file", "Create or overwrite a text file with the given content.",
    {"path": "file path", "content": "text to write"},
    schema={
        "path": {"type": "string", "description": "file path to write"},
        "content": {"type": "string", "description": "full text content"},
    },
)
def write_file(path, content):
    path = _resolve(path)
    parent = os.path.dirname(os.path.abspath(path))
    if parent:
        os.makedirs(parent, exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        f.write(content)
    return f"wrote {len(content)} chars to {path}"


@register(
    "append_file", "Append text to a file, creating it if needed.",
    {"path": "file path", "content": "text to append"},
    schema={
        "path": {"type": "string", "description": "file path to append to"},
        "content": {"type": "string", "description": "text to append"},
    },
)
def append_file(path, content):
    path = _resolve(path)
    parent = os.path.dirname(os.path.abspath(path))
    if parent:
        os.makedirs(parent, exist_ok=True)
    with open(path, "a", encoding="utf-8") as f:
        f.write(content)
    return f"appended {len(content)} chars to {path}"


@register(
    "list_dir", "List files and folders in a directory.",
    {"path": "directory path"},
    schema={"path": {"type": "string", "description": "directory to list"}},
)
def list_dir(path):
    path = _resolve(path) if path else _resolve(".")
    entries = []
    for name in sorted(os.listdir(path)):
        full = os.path.join(path, name)
        entries.append(("DIR  " if os.path.isdir(full) else "FILE ") + name)
    return "\n".join(entries) or "(empty)"


@register(
    "find_files", "Find files matching a glob pattern (e.g. **/*.py).",
    {"pattern": "glob pattern", "root": "directory to search from (optional)"},
    schema={
        "pattern": {"type": "string", "description": "glob pattern like **/*.txt"},
        "root": {"type": "string", "description": "base directory (default '.')"},
    },
    required=["pattern"],
)
def find_files(pattern, root="."):
    base = os.path.abspath(_resolve(root))
    matches = glob.glob(os.path.join(base, pattern), recursive=True)
    matches = [os.path.relpath(m, base) for m in sorted(matches)][:200]
    return "\n".join(matches) or "(no matches)"
