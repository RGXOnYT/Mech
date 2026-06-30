"""Utility tools: math/python eval and current time.

A template for new tools — import .registry, decorate with @register, done.
The registry auto-advertises them to the model in both native and text modes.
"""
import datetime, math
from .registry import register


@register(
    "current_time", "Get the current local date and time (ISO 8601).",
    {},
    schema={},
    required=[],
)
def current_time():
    return datetime.datetime.now().isoformat(timespec="seconds")


# A deliberately small, safe namespace for arithmetic expressions.
_SAFE = {k: getattr(math, k) for k in dir(math) if not k.startswith("_")}
_SAFE.update({"abs": abs, "round": round, "min": min, "max": max, "sum": sum, "pow": pow})


@register(
    "calc", "Evaluate a math expression (supports the Python math module).",
    {"expression": "e.g. 'sqrt(2) * 3' or '(5+7)/2'"},
    schema={"expression": {"type": "string", "description": "math expression to evaluate"}},
)
def calc(expression):
    try:
        result = eval(expression, {"__builtins__": {}}, _SAFE)  # noqa: S307 (sandboxed)
        return str(result)
    except Exception as e:
        return f"[error] could not evaluate {expression!r}: {e}"
