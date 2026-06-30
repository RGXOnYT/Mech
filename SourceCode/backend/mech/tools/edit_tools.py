"""Editing tools: surgical find/replace and directory creation.

These round out the file_tools so Mech can behave like a real coding agent —
making targeted edits instead of rewriting whole files.
"""
import os
from .registry import register
from .file_tools import _resolve


@register(
    "edit_file",
    "Replace the first occurrence of old_text with new_text in a file. "
    "old_text must match exactly (including whitespace). Use for surgical edits.",
    {
        "path": "file path to edit",
        "old_text": "exact text to find",
        "new_text": "text to replace it with",
    },
    schema={
        "path": {"type": "string", "description": "file path to edit"},
        "old_text": {"type": "string", "description": "exact text to find"},
        "new_text": {"type": "string", "description": "replacement text"},
        "all": {"type": "boolean", "description": "replace every occurrence (default false)"},
    },
    required=["path", "old_text", "new_text"],
)
def edit_file(path, old_text, new_text, all=False):
    path = _resolve(path)
    with open(path, "r", encoding="utf-8", errors="replace") as f:
        data = f.read()
    count = data.count(old_text)
    if count == 0:
        return f"[error] old_text not found in {path}; no changes made."
    if all:
        data = data.replace(old_text, new_text)
        n = count
    else:
        if count > 1:
            return (f"[error] old_text appears {count} times in {path}; it must be "
                    f"unique. Add more surrounding context or pass all=true.")
        data = data.replace(old_text, new_text, 1)
        n = 1
    with open(path, "w", encoding="utf-8") as f:
        f.write(data)
    return f"edited {path}: replaced {n} occurrence(s)"


@register(
    "make_dir", "Create a directory (and any missing parents).",
    {"path": "directory path to create"},
    schema={"path": {"type": "string", "description": "directory path to create"}},
)
def make_dir(path):
    path = _resolve(path)
    os.makedirs(path, exist_ok=True)
    return f"created directory {path}"
