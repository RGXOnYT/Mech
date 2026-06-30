"""Tool registry — @register a function, then list/run/advertise by name.

Each tool carries:
  - name, description
  - params: {arg_name: "description"}  (human/model-readable)
  - schema: optional explicit JSON-schema 'properties' dict for native
            function-calling. If omitted, it's auto-derived from `params`
            (every param treated as a string). Use `required` to mark
            which args are mandatory (defaults to all params).

The registry exposes three views of the same tools:
  - spec_text()        -> prose catalogue for the text-protocol fallback
  - openai_schemas()   -> [{type:function, function:{...}}] for native calling
  - run(name, args)    -> execute and return a string observation
"""
_TOOLS = {}


def register(name, description, params, schema=None, required=None):
    """Register a tool.

    params:   {arg_name: 'description'} — always required, drives the fallback.
    schema:   optional {arg_name: {type, description, ...}} JSON-schema props.
    required: optional list of required arg names (defaults to all params).
    """
    def deco(fn):
        _TOOLS[name] = {
            "name": name,
            "description": description,
            "params": params or {},
            "schema": schema,
            "required": required,
            "fn": fn,
        }
        return fn
    return deco


def all_tools():
    return list(_TOOLS.values())


def get(name):
    return _TOOLS.get(name)


def spec_text():
    """Human/model-readable catalogue injected into the system prompt (fallback)."""
    if not _TOOLS:
        return "(no tools available)"
    lines = []
    for t in _TOOLS.values():
        args = ", ".join(f"{k}: {v}" for k, v in t["params"].items()) or "(none)"
        lines.append(f"- {t['name']}({args}) — {t['description']}")
    return "\n".join(lines)


def _properties(t):
    """Build a JSON-schema 'properties' object for one tool."""
    if t.get("schema"):
        return dict(t["schema"])
    # auto-derive: every advertised param is a string argument
    return {
        arg: {"type": "string", "description": desc}
        for arg, desc in t["params"].items()
    }


def openai_schemas():
    """Return the tools in OpenAI / proxy function-calling format."""
    schemas = []
    for t in _TOOLS.values():
        props = _properties(t)
        required = t.get("required")
        if required is None:
            required = list(props.keys())
        schemas.append({
            "type": "function",
            "function": {
                "name": t["name"],
                "description": t["description"],
                "parameters": {
                    "type": "object",
                    "properties": props,
                    "required": required,
                },
            },
        })
    return schemas


def run(name, args):
    """Execute a tool by name. Always returns a string observation, never raises."""
    t = _TOOLS.get(name)
    if not t:
        avail = ", ".join(_TOOLS.keys()) or "(none)"
        return f"[error] unknown tool: {name!r}. Available: {avail}"
    if not isinstance(args, dict):
        return f"[error] {name}: args must be an object, got {type(args).__name__}"
    try:
        result = t["fn"](**args)
        return str(result)
    except TypeError as e:
        # usually wrong/missing/extra arguments
        expected = ", ".join(t["params"].keys()) or "(none)"
        return f"[error] bad arguments for {name}: {e}. Expected: {expected}"
    except Exception as e:
        return f"[error] {name} failed: {type(e).__name__}: {e}"
