"""ReasoningAgent — the upgraded Mech agent loop.

Drop-in compatible with mech.agent.MechAgent (same __init__(config) and
chat(messages) -> {content, steps}), but with a smarter control loop.

Loop shape per turn:

  1. Build a system prompt = base + (planning preamble) + (tool catalogue).
  2. Ask the provider for a turn.
  3. If it returned tool calls (native) OR a text TOOL: line, execute them
     (native batches run in parallel via Executor), append the observations,
     and loop.
  4. If it returned a plain answer, that's the final response.
  5. If we exhaust the iteration budget, do ONE final no-tools turn so the
     model can summarise what it found instead of returning a blunt stop.

The text-protocol fallback now accepts EITHER a single `TOOL:` line or a JSON
array of calls under `TOOLS:`, so weaker models can still batch.
"""
import json
import re
import urllib.error

from .. import providers
from ..agent import _project_preamble
from ..tools import registry
from . import directives
from .executor import Executor
from .safety import Jail

_TOOL_RE = re.compile(r"TOOLS?:\s*(\[.*\]|\{.*\})", re.S)

# Phrases where the model ASSERTS it performed a real action. If a final
# answer matches one of these but the turn executed ZERO tools, the action
# never actually happened — the model is hallucinating success. We bounce it
# once, forcing a real tool call or an honest correction.
_ACTION_CLAIM_RE = re.compile(
    r"\b(?:i(?:'ve| have)?\s+(?:created|wrote|written|made|saved|added|updated"
    r"|edited|modified|deleted|removed|renamed|moved|copied|installed|ran|executed"
    r"|built|generated|fixed|implemented|set up|configured)"
    r"|(?:the\s+)?(?:file|files|script|folder|directory|change(?:s)?|code|function)"
    r"\s+(?:has|have|was|were|is|are)\s+(?:been\s+)?"
    r"(?:created|written|saved|added|updated|edited|modified|deleted|removed|done)"
    # Models often narrate by NAMING the tool as if they'd run it, e.g.
    # \"I used write_file\", \"I just read_file it back\", \"I'll run_command\".
    # Catch a tool name preceded by a first-person verb of doing/using.
    r"|i(?:'ll| will|'ve| have| just| already)?\s+(?:used|using|use|ran|run|called"
    r"|invoked|executed)?\s*(?:the\s+)?(?:write_file|read_file|run_command|edit_file"
    r"|append_file|create_directory|delete_file|move_file)\b"
    # Or a bare 'content confirmed' style success report with no tool having run.
    r"|content\s+confirmed)\b",
    re.I,
)

_PLAN_PREAMBLE = (
    "\n\nWork in a tight plan-act-check loop. Before acting on anything"
    " non-trivial, state a one-line plan. Then call the tools you need; when"
    " several tool calls are independent, request them together so they run at"
    " once. After each result, briefly check whether it matched your"
    " expectation and adjust. Stop as soon as the task is done and give a"
    " direct final answer with no tool call."
)

_TOOL_PROTOCOL = (
    "\n\n# You have tools and you CAN use them\n\n"
    "You are a tool-using agent with a real, working toolkit (listed below)."
    " Each tool runs for real on the user's machine and returns you the real"
    " result. Use them to actually do the work — read/write files, run shell"
    " commands, search, and more. Never say you are unable to do something one"
    " of these tools can do, and never just describe what you would do: call"
    " the tool.\n\n"
    "To call tools, if your provider supports native function calling, just"
    " call them. Otherwise emit exactly one line and nothing else:\n"
    "  TOOL: {\"name\": \"<tool>\", \"args\": {<args>}}\n"
    "or, to run several independent tools at once:\n"
    "  TOOLS: [{\"name\": \"...\", \"args\": {...}}, ...]\n"
    "You'll receive each result as an OBSERVATION, then continue. When done,"
    " reply normally with no TOOL line.\n\nAvailable tools:\n"
)


class ReasoningAgent:
    def __init__(self, config):
        self.config = config
        rc = (config or {}).get("reason", {}) or {}
        self.executor = Executor(
            jail=Jail.from_config(config),
            max_retries=int(rc.get("max_retries", 2)),
            backoff=float(rc.get("backoff", 0.6)),
            max_workers=int(rc.get("max_workers", 4)),
        )

    # --- config-derived helpers (mirror MechAgent) -----------------------
    def _provider(self):
        from .. import config as cfgmod
        return cfgmod.active_provider(self.config)

    def _tools_on(self):
        return bool(self.config.get("tools_enabled", True)) and bool(registry.all_tools())

    def _system(self, with_tools=True, protocol="json"):
        base = self.config.get("system_prompt", "You are Mech.")
        # Project root injected FIRST (above plan + tool preamble) so it's the
        # first thing the model reads and survives any long system_prompt
        # override. The model can then always quote the exact path back.
        sysmsg = base + _project_preamble()
        if with_tools and self._tools_on():
            sysmsg += _PLAN_PREAMBLE
            if protocol == "directive":
                # Inline-directive surface: the model writes @@FILE/@@VIEW/@@SHELL
                # in its prose; no JSON and no native function-calling schema.
                sysmsg += directives.PROTOCOL_TEXT
            else:
                sysmsg += _TOOL_PROTOCOL + registry.spec_text()
        return sysmsg

    # --- per-request option resolution -----------------------------------
    # Effort tiers (Oblivion-style): each maps to a tool-iteration budget.
    # 'hypercode' is the peak tier — exhaustive, maximum budget.
    _EFFORT_ITERS = {"low": 2, "medium": 6, "high": 14, "hypercode": 24}
    # reasoning_effort only understands low/medium/high, so hypercode rides on
    # 'high' at the provider while still getting the bigger local budget.
    _PROVIDER_EFFORT = {"low": "low", "medium": "medium",
                        "high": "high", "hypercode": "high"}

    # Provider names whose models reliably support native function calling /
    # the JSON TOOL: protocol. For these we keep protocol='json' so the model
    # uses real native tool calls. Everything else (a generic proxy, small keyed
    # models) defaults to the inline-directive surface, which weaker models can
    # emit far more reliably — they were narrating instead of acting under the
    # JSON default. An explicit UI protocol always overrides this. Matched
    # case-insensitively as a substring of the provider name OR its base_url
    # host, so e.g. 'openrouter', 'openai', 'anthropic' are recognised however
    # the provider is keyed.
    _NATIVE_TOOL_PROVIDERS = (
        "openai", "anthropic", "openrouter", "opencode", "groq",
        "mistral", "together", "deepseek", "fireworks", "azure",
    )

    def _default_protocol(self):
        """Pick the tool protocol for the active provider when the UI sent none.

        Big API providers with solid native function calling -> 'json'.
        Local / proxy / weaker keyed providers -> 'directive' (inline
        @@FILE/@@VIEW/@@SHELL), which they can produce reliably. Never raises;
        falls back to 'directive' (the safer 'it actually executes' default)
        if the provider can't be read.
        """
        try:
            prov = self._provider() or {}
        except Exception:
            return "directive"
        hay = (str(prov.get("name", "")) + " "
               + str(prov.get("base_url", ""))).lower()
        for marker in self._NATIVE_TOOL_PROVIDERS:
            if marker in hay:
                return "json"
        return "directive"

    def _permission_gate(self):
        """Return a gate(tool_name)->blocked_msg|None bound to the live executor.

        The directive backend uses this so @@FILE/@@VIEW/@@SHELL obey the same
        allow/safe/deny permission modes as the JSON tools.
        """
        return self.executor._permission_block

    def _resolve_options(self, options):
        """Normalise the per-request options dict from the UI.

        Returns (mode, effort, tools_on, max_iter, permission, protocol). In
        CHAT mode tools are hard off no matter the global config — the model
        gets a plain conversational turn with no tool catalogue and no native
        function-calling schema. Permission defaults to 'allow' when the UI
        doesn't pass one. Protocol selects how the model invokes tools:
        'json' (native function calling / TOOL: lines) or 'directive' (inline
        @@FILE/@@VIEW/@@SHELL directives scanned from the reply text). When the
        UI sends no protocol the default is chosen per-provider by
        _default_protocol: json for big API providers, directive for weaker
        local/proxy/keyed models.
        """
        opts = options or {}
        mode = (opts.get("mode") or "agent").lower()
        effort = (opts.get("effort") or "medium").lower()
        if effort not in self._EFFORT_ITERS:
            effort = "medium"
        permission = (opts.get("permission") or "allow").lower()
        if permission not in ("allow", "safe", "deny"):
            permission = "allow"
        # Explicit UI choice always wins. When the UI sends nothing, pick the
        # protocol from the active provider: native JSON for big API models,
        # inline directives for weaker local/proxy/keyed models (modular —
        # see _default_protocol).
        protocol = (opts.get("protocol") or opts.get("toolProtocol") or "").lower()
        if protocol not in ("json", "directive"):
            protocol = self._default_protocol()
        tools_on = (mode != "chat") and self._tools_on()
        if tools_on:
            max_iter = self._EFFORT_ITERS[effort]
        else:
            max_iter = 1  # chat mode: a single conversational turn
        return mode, effort, tools_on, max_iter, permission, protocol

    # Injected once at the top of an agent-mode turn so the model knows its
    # tool calls run for real on this machine right now (not hypothetically).
    _LIVE_TOOLS_NOTICE = (
        "\n\nAGENT MODE IS ACTIVE. You have a real, working set of tools and you"
        " CAN use them. Your tool calls execute for real on the user's machine"
        " the moment you make them, and you receive the real results back. This"
        " is not a simulation, a demo, or a roleplay. When the user asks for"
        " something you have a tool for, use the tool and actually do it —"
        " never reply that you are unable to, and never just describe what you"
        " would do. Reach for the right tool and act."
    )

    # --- entrypoint -------------------------------------------------------
    def chat(self, messages, options=None):
        mode, effort, tools_on, max_iter, permission, protocol = \
            self._resolve_options(options)

        # Stamp the UI-selected project root for THIS turn before building the
        # system prompt or running any tool, so the preamble, relative-path
        # resolution, and file/shell tools all target the chosen project rather
        # than the folder Mech itself lives in. None/invalid clears to MECH_ROOT.
        from ..agent import set_active_root
        opts = options or {}
        set_active_root(opts.get("project") or opts.get("projectRoot")
                        or opts.get("cwd") or opts.get("root"))

        # Apply this turn's permission mode to the shared executor before any
        # tool can run (allow / safe / deny enforced at the execution site).
        self.executor.permission = permission

        system = self._system(with_tools=tools_on, protocol=protocol)
        if tools_on:
            system += self._LIVE_TOOLS_NOTICE
            if permission == "safe":
                system += (" Note: permissions are SAFE this turn — only read-only"
                           " tools will run; write/delete/shell tools are blocked.")
            elif permission == "deny":
                system += (" Note: permissions are DENY this turn — no tool will"
                           " execute; answer from what you already know.")
        convo = [{"role": "system", "content": system}]
        convo += [m for m in messages if m.get("role") in ("user", "assistant")]

        provider = self._provider()
        # In directive mode the model writes @@FILE/@@VIEW/@@SHELL inline, so we
        # do NOT advertise native function schemas — only the directive surface.
        use_directives = tools_on and protocol == "directive"
        tool_schemas = (registry.openai_schemas()
                        if (tools_on and not use_directives) else None)
        gate = self._permission_gate()
        prov_effort = self._PROVIDER_EFFORT.get(effort, "medium")
        steps = []
        bounced_false_claim = False  # guard fires at most once per turn

        for _ in range(max_iter):
            from ..agent import _set_status, _clear_status
            _set_status("Waiting for model response...")
            reply, err = self._provider_turn(provider, convo, tool_schemas, prov_effort)
            if err is not None:
                _clear_status()
                return {"content": err, "steps": steps}
            _clear_status()

            content = (reply.get("content") or "").strip()
            native_calls = reply.get("tool_calls") or []

            # ---- inline-directive backend (@@FILE / @@VIEW / @@SHELL) -----
            # When directive mode is active, scan the whole reply for directives,
            # run them all for real, and feed the collected results back so the
            # model can continue — exactly the execute-then-feed-back loop.
            if use_directives:
                ran, feedback = directives.execute(content, steps, gate)
                if ran:
                    convo.append({"role": "assistant", "content": content})
                    convo.append({"role": "user",
                                  "content": f"RESULTS:\n{feedback}"})
                    continue
                # No directive in the reply -> treat as a (possibly final) answer,
                # but still apply the claim-without-action guard below.
                if (not bounced_false_claim and not steps
                        and _ACTION_CLAIM_RE.search(content)):
                    bounced_false_claim = True
                    convo.append({"role": "assistant", "content": content})
                    convo.append({"role": "user", "content": (
                        "You stated you performed an action, but you did NOT"
                        " emit any @@FILE/@@VIEW/@@SHELL directive this turn, so"
                        " nothing actually happened. Do it for real now with a"
                        " directive, or correct your answer to say it was NOT"
                        " done. Never claim success without a directive.")})
                    continue
                return {"content": content, "steps": steps}

            # ---- native function calls (run the batch in parallel) -------
            if tools_on and native_calls:
                convo.append(self._assistant_toolcall_msg(content, native_calls))
                for r in self.executor.run_batch(native_calls, steps):
                    convo.append({
                        "role": "tool",
                        "tool_call_id": r["id"],
                        "name": r["name"],
                        "content": r["observation"],
                    })
                continue

            # ---- text-protocol fallback (TOOL: or TOOLS:) ----------------
            m = _TOOL_RE.search(content) if tools_on else None
            if not m:
                # CLAIM-WITHOUT-ACTION GUARD: the model gave a plain answer with
                # no tool call. If it ASSERTS it did real work yet not a single
                # tool ran this turn, the work never happened — don't relay the
                # lie. Bounce once, forcing a real tool call or an honest
                # correction. After one bounce we let it through to avoid spin.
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
                return {"content": content, "steps": steps}

            calls, parse_err = self._parse_text_calls(m.group(1))
            convo.append({"role": "assistant", "content": content})
            if parse_err:
                convo.append({"role": "user",
                              "content": f"OBSERVATION (parse error): {parse_err}"})
                continue
            for r in self.executor.run_batch(calls, steps):
                convo.append({"role": "user",
                              "content": f"OBSERVATION ({r['name']}):\n{r['observation']}"})

        # ---- budget exhausted: one graceful summarising turn -------------
        # (chat mode has max_iter=1 and returns above, so this only fires for
        #  agent-mode turns that genuinely ran out of tool iterations.)
        return self._final_summary(provider, convo, steps, prov_effort)

    # --- provider call with the same calm error handling as MechAgent ----
    def _provider_turn(self, provider, convo, tool_schemas, effort=None):
        """Returns (reply, None) on success or (None, message) on a handled error."""
        try:
            return providers.chat(provider, convo, tools=tool_schemas, effort=effort), None
        except providers.ProviderUnavailable as e:
            return None, f"\u26a0\ufe0f {e}"
        except urllib.error.HTTPError as e:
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
            return None, (f"\u26a0\ufe0f {pname}: {hint} "
                          f"You can switch providers from the model picker.")
        except Exception as e:
            pname = provider.get("name", "provider")
            return None, (f"\u26a0\ufe0f {pname} hit an unexpected error and the turn "
                          f"was stopped. Try another model or provider. ({e})")

    def _final_summary(self, provider, convo, steps, effort=None):
        """Last turn with tools disabled so the model wraps up cleanly."""
        convo.append({
            "role": "user",
            "content": ("You've reached the tool-use budget for this turn. "
                        "Give your best final answer now using what you have, "
                        "with no further tool calls."),
        })
        reply, err = self._provider_turn(provider, convo, tool_schemas=None,
                                         effort=effort)
        if err is not None:
            return {"content": err, "steps": steps}
        content = (reply.get("content") or "").strip()
        return {"content": content or "(stopped: reached the tool-use budget)",
                "steps": steps}

    # --- message shaping --------------------------------------------------
    @staticmethod
    def _assistant_toolcall_msg(content, native_calls):
        return {
            "role": "assistant",
            "content": content or None,
            "tool_calls": [
                {
                    "id": c["id"],
                    "type": "function",
                    "function": {"name": c["name"], "arguments": json.dumps(c["args"])},
                }
                for c in native_calls
            ],
        }

    @staticmethod
    def _parse_text_calls(raw):
        """Parse a TOOL/TOOLS blob into a normalised call list.

        Accepts a single object or a JSON array. Returns (calls, error) where
        calls = [{"id", "name", "args"}].
        """
        try:
            data = json.loads(raw)
        except Exception as e:
            return [], f"invalid JSON in tool call: {e}"
        items = data if isinstance(data, list) else [data]
        calls = []
        for i, call in enumerate(items):
            if not isinstance(call, dict):
                return [], "each tool call must be a JSON object"
            name = call.get("name")
            args = call.get("args", {})
            if not name:
                return [], "a tool call is missing 'name'"
            if not isinstance(args, dict):
                return [], "'args' must be a JSON object"
            calls.append({"id": f"text_{i}", "name": name, "args": args})
        return calls, None
