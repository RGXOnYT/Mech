"""MechAgent — a functional, provider-agnostic tool-calling agent loop.

Two tool-calling paths, transparently unified:

  1. NATIVE function-calling (preferred). We advertise tools via the provider's
     `tools` parameter. The model returns structured `tool_calls`; we execute
     each, append a `tool` role message with the result, and loop.

  2. TEXT-PROTOCOL fallback (for models/proxies without native tools). The
     model emits a single line:
         TOOL: {"name": "...", "args": {...}}
     We execute it, feed the result back as an OBSERVATION, and loop.

The loop runs until the model produces a final answer with no tool calls, or we
hit max_tool_iterations. Every tool execution is wrapped so a failing tool
becomes an observation the model can recover from rather than crashing the turn.
"""
import json, os, platform, re, sys, threading, urllib.error
from . import providers
from .tools import registry

_TOOL_RE = re.compile(r"TOOL:\s*(\{.*\})", re.S)

# See reason/core.py — phrases asserting a real action was performed. Used to
# catch a final answer that claims success while zero tools actually ran.
_ACTION_CLAIM_RE = re.compile(
    r"\b(?:i(?:'ve| have)?\s+(?:created|wrote|written|made|saved|added|updated"
    r"|edited|modified|deleted|removed|renamed|moved|copied|installed|ran|executed"
    r"|built|generated|fixed|implemented|set up|configured)"
    r"|(?:the\s+)?(?:file|files|script|folder|directory|change(?:s)?|code|function)"
    r"\s+(?:has|have|was|were|is|are)\s+(?:been\s+)?"
    r"(?:created|written|saved|added|updated|edited|modified|deleted|removed|done))\b",
    re.I,
)


# Per-request project root. The UI's project picker sends a path in the chat
# options; the agent stamps it here BEFORE building the system prompt or running
# any tool, so the preamble, relative-path resolution, and file/shell tools all
# agree on one working directory for the turn. None => fall back to MECH_ROOT.
# Uses thread-local storage so concurrent requests don't clobber each other.
_thread_local = threading.local()

# Live status for the renderer to poll. Updated by the agent as it works.
# Also thread-local so concurrent requests don't garble each other's status.
_status_local = threading.local()


def get_status():
    """Return the current agent status (thread-safe via thread-local)."""
    st = getattr(_status_local, "data", None)
    if st is None:
        return {"message": "", "tool": "", "file": ""}
    return dict(st)


def _set_status(message, tool="", file=""):
    """Update the live status (thread-safe via thread-local)."""
    st = getattr(_status_local, "data", None)
    if st is None:
        st = {"message": "", "tool": "", "file": ""}
        _status_local.data = st
    st["message"] = message
    st["tool"] = tool
    st["file"] = file


def _clear_status():
    st = getattr(_status_local, "data", None)
    if st is not None:
        st["message"] = ""
        st["tool"] = ""
        st["file"] = ""


def set_active_root(path):
    """Set the working directory for the current turn (None clears it)."""
    if path and isinstance(path, str) and os.path.isdir(path):
        _thread_local.active_root = os.path.abspath(path)
    else:
        _thread_local.active_root = None
    return getattr(_thread_local, "active_root", None)


def _project_root():
    """Absolute path of the project the tools should operate in.

    Priority: the per-request project root the UI selected (set_active_root) >
    the MECH_ROOT env the Electron main process exports > the process cwd. This
    is why the project picker now actually works: a selected project overrides
    the folder Mech itself happens to live in.
    """
    return getattr(_thread_local, "active_root", None) or os.environ.get("MECH_ROOT") or os.getcwd()


def _shell_kind():
    """Best-effort: name of the shell `run_command` actually invokes.

    Exposed so the model doesn't waste a turn asking "which shell?" or
    constructing `bash -lc "..."` on Windows where the shell is `cmd.exe`.
    """
    if sys.platform.startswith("win"):
        return os.environ.get("COMSPEC") or "cmd.exe"
    return os.environ.get("SHELL") or "/bin/sh"


def _project_name(root):
    return os.path.basename(root.rstrip("/\\")) or root


def _list_top_level(root, limit=12):
    """One-line directory listing of the project root.

    Cheap (`os.listdir`), bounded to `limit` entries, with dirs suffixed `/`.
    Gives the model immediate orientation (what kind of project is this?) so
    it can pick sensible tools and paths on the first turn.
    """
    try:
        entries = sorted(os.listdir(root))
    except Exception:
        return []
    out, count = [], 0
    for name in entries:
        if name.startswith(".") and name not in (".env", ".gitignore"):
            continue
        full = os.path.join(root, name)
        try:
            is_dir = os.path.isdir(full)
        except OSError:
            continue
        out.append(name + ("/" if is_dir else ""))
        count += 1
        if count >= limit:
            out.append("…")
            break
    return out


def _project_preamble():
    """Cursor-style project context block injected at the TOP of every system prompt.

    Tells the model, in one read, everything it needs to act on the user's
    machine without guessing:
      • the absolute working directory it must use,
      • the OS and shell its `run_command` tool will actually execute in,
      • the project name and a one-glance directory listing,
      • an explicit reminder that tool calls run for real, not as a simulation,
      • the instruction to echo the path back to the user when relevant.

    Injected on every turn so the answer never depends on prior-turn memory.
    """
    root = _project_root()
    name = _project_name(root)
    listing = _list_top_level(root)
    listing_str = ("\n  ".join(listing)) if listing else "(empty or unreadable)"
    return (
        f"\n\n# Project context — THIS IS YOUR WORKSPACE, ACT HERE\n\n"
        f"You are an agent operating inside a REAL project on the user's "
        f"machine RIGHT NOW. You have a working set of tools and they execute "
        f"FOR REAL against the directory below — reading, writing, and running "
        f"things on a live machine. This is not a simulation, a roleplay, or a "
        f"hypothetical. When the user asks you to do something in this project, "
        f"DO IT with your tools instead of describing what you would do.\n\n"
        f"- Project name: {name}\n"
        f"- Working directory (cwd): {root}\n"
        f"- Platform: {platform.system()} {platform.release()} "
        f"({platform.machine()})\n"
        f"- Shell: {_shell_kind()}\n"
        f"- Python: {sys.version.split()[0]}\n"
        f"\n"
        f"Top-level entries in the working directory:\n"
        f"  {listing_str}\n"
        f"\n"
        f"RULES FOR THIS WORKSPACE — follow them every turn:\n"
        f"1. This directory, \"{root}\", is where ALL of your work happens. "
        f"Every file you read or write and every command you run targets it.\n"
        f"2. Always use absolute paths starting with \"{root}\". Never guess a "
        f"working directory — it is guaranteed to be \"{root}\".\n"
        f"3. If the user pastes a relative path, resolve it against \"{root}\" "
        f"before acting on it.\n"
        f"4. To understand the project before changing it, use your tools to "
        f"list and read files in \"{root}\" first — do not assume its contents.\n"
        f"5. When you mention the project back to the user, print the path as "
        f"\"{root}\" so they can see exactly where the work happened.\n"
        f"\n"
        f"Do not refuse, stall, or ask the user to do something themselves "
        f"that one of your tools can do here. Reach for the right tool and act."
    )


def _tool_preamble():
    return (
        "\n\n# You have tools and you CAN use them\n\n"
        "You are a tool-using agent. The tools listed below are real and "
        "available to you right now; calling one runs it for real and returns "
        "you the real result. Use them whenever they help — read and write "
        "files, run shell commands, search, and more. Do not claim you are "
        "unable to do something a tool can do; just call the tool.\n\n"
        "If your provider supports native function calling, call the tool "
        "directly. Otherwise, to call a tool output exactly one line and "
        "nothing else:\n"
        "TOOL: {\"name\": \"<tool>\", \"args\": {<args>}}\n"
        "You'll receive the result as an OBSERVATION, then continue. "
        "When you're done, reply normally with no TOOL line.\n\n"
        "Available tools:\n" + registry.spec_text()
    )


class MechAgent:
    def __init__(self, config):
        self.config = config

    # --- config-derived helpers ------------------------------------------
    def _provider(self):
        from . import config as cfgmod
        return cfgmod.active_provider(self.config)

    def _tools_on(self):
        return bool(self.config.get("tools_enabled", True)) and bool(registry.all_tools())

    def _system(self, with_tools=True):
        base = self.config.get("system_prompt", "You are Mech.")
        # Project root goes FIRST so it's never lost below the tool catalogue
        # or a long system_prompt override. The tool preamble is appended last.
        sysmsg = base + _project_preamble()
        if with_tools and self._tools_on():
            sysmsg += _tool_preamble()
        return sysmsg

    # --- the main entrypoint ---------------------------------------------
    def chat(self, messages, options=None):
        """messages: [{role, content}] from the UI. Returns {content, steps?}.

        options (optional): {"mode": "chat"|"agent", "effort": ...}. CHAT mode
        hard-disables tools for this turn.
        """
        opts = options or {}
        # Stamp the UI-selected project root for this turn (None => MECH_ROOT),
        # so file/shell tools and the preamble target the chosen project.
        set_active_root(opts.get("project") or opts.get("projectRoot")
                        or opts.get("cwd") or opts.get("root"))
        chat_mode = (opts.get("mode") or "agent").lower() == "chat"
        tools_on = (not chat_mode) and self._tools_on()
        convo = [{"role": "system", "content": self._system(with_tools=tools_on)}]
        convo += [m for m in messages if m.get("role") in ("user", "assistant")]

        provider = self._provider()
        tool_schemas = registry.openai_schemas() if tools_on else None
        max_iter = int(self.config.get("max_tool_iterations", 6)) if tools_on else 1

        steps = []  # trace of tool calls for the UI / debugging
        bounced_false_claim = False  # claim-without-action guard, fires once

        for _ in range(max_iter + 1):
            _set_status("Waiting for model response...")
            try:
                reply = providers.chat(provider, convo, tools=tool_schemas)
            except providers.ProviderUnavailable as e:
                _clear_status()
                return {"content": f"⚠️ {e}", "steps": steps}
            except urllib.error.HTTPError as e:
                _clear_status()
                pname = provider.get("name", "provider")
                hints = {
                    400: "the request was rejected (400). The model may not accept this payload.",
                    401: "authentication failed (401). Check this provider's API key in Settings.",
                    403: "access was denied (403). The API key may lack permission for this model.",
                    404: "the model or endpoint wasn't found (404). Pick a different model.",
                    422: "the request was unprocessable (422). The model may not accept tools.",
                    429: "rate limited (429). Wait a moment and try again.",
                }
                hint = hints.get(e.code, f"it returned HTTP {e.code}.")
                return {"content": f"⚠️ {pname}: {hint} "
                                   f"You can switch providers from the model picker.",
                        "steps": steps}
            except Exception as e:
                _clear_status()
                pname = provider.get("name", "provider")
                return {"content": f"⚠️ {pname} hit an unexpected error and the turn "
                                   f"was stopped. Try another model or provider. ({e})",
                        "steps": steps}
            _clear_status()

            content = (reply.get("content") or "").strip()
            native_calls = reply.get("tool_calls") or []

            # ---- path 1: native function calls -------------------------
            if tools_on and native_calls:
                # record the assistant's tool-call turn verbatim
                convo.append({
                    "role": "assistant",
                    "content": content or None,
                    "tool_calls": [
                        {
                            "id": c["id"],
                            "type": "function",
                            "function": {
                                "name": c["name"],
                                "arguments": json.dumps(c["args"]),
                            },
                        }
                        for c in native_calls
                    ],
                })
                for c in native_calls:
                    observation = self._exec(c["name"], c["args"], steps)
                    convo.append({
                        "role": "tool",
                        "tool_call_id": c["id"],
                        "name": c["name"],
                        "content": observation,
                    })
                continue  # loop: let the model use the results

            # ---- path 2: text-protocol fallback ------------------------
            m = _TOOL_RE.search(content) if tools_on else None
            if not m:
                # CLAIM-WITHOUT-ACTION GUARD: a plain answer with no tool call.
                # If it asserts real work was done yet zero tools ran this turn,
                # the work never happened — bounce once to force a real tool
                # call or an honest correction, then let it through to avoid spin.
                if (tools_on and not bounced_false_claim and not steps
                        and _ACTION_CLAIM_RE.search(content)):
                    bounced_false_claim = True
                    convo.append({"role": "assistant", "content": content})
                    convo.append({"role": "user", "content": (
                        "You stated you performed an action (creating, writing,"
                        " editing, running, etc.), but you did NOT call any tool"
                        " this turn, so nothing actually happened on the machine."
                        " Do the work for real now by calling the appropriate"
                        " tool, or if you cannot, correct your answer to clearly"
                        " say it was NOT done. Do not claim success without a"
                        " tool call.")})
                    continue
                # no tool call of any kind -> this is the final answer
                return {"content": content, "steps": steps}

            name, args, parse_err = self._parse_text_call(m.group(1))
            if parse_err:
                # feed the parse error back so the model can correct itself
                convo.append({"role": "assistant", "content": content})
                convo.append({"role": "user",
                              "content": f"OBSERVATION (parse error): {parse_err}"})
                continue

            observation = self._exec(name, args, steps)
            convo.append({"role": "assistant", "content": content})
            convo.append({"role": "user",
                          "content": f"OBSERVATION ({name}):\n{observation}"})

        return {"content": "(stopped: reached max tool iterations)", "steps": steps}

    # --- internals --------------------------------------------------------
    def _exec(self, name, args, steps):
        """Run one tool, record the step, and return the string observation."""
        # Extract file info from args for live status
        file_info = ""
        for key in ("file_path", "path", "file", "filename"):
            if key in args and args[key]:
                file_info = os.path.basename(str(args[key]))
                break
        _set_status(f"Executing {name}...", tool=name, file=file_info)
        try:
            observation = registry.run(name, args)
        finally:
            _clear_status()
        steps.append({
            "tool": name,
            "args": args,
            "result": observation[:500] + ("…" if len(observation) > 500 else ""),
        })
        return observation

    @staticmethod
    def _parse_text_call(raw):
        """Parse a TOOL: {...} JSON blob. Returns (name, args, error)."""
        try:
            call = json.loads(raw)
        except Exception as e:
            return None, None, f"invalid JSON in TOOL call: {e}"
        if not isinstance(call, dict):
            return None, None, "TOOL call must be a JSON object"
        name = call.get("name")
        args = call.get("args", {})
        if not name:
            return None, None, "TOOL call missing 'name'"
        if not isinstance(args, dict):
            return None, None, "'args' must be a JSON object"
        return name, args, None
