"""Provider layer — proxy and api-key, all OpenAI-compatible-ish.

No third-party deps: uses urllib from the stdlib.

`chat()` returns a normalized assistant turn:
    {"content": str|None, "tool_calls": [{"id", "name", "args"}]}
so the agent can drive a native function-calling loop. When the provider
doesn't support native tools (or none are passed) tool_calls is an empty list
and the agent falls back to the text TOOL: protocol.
"""
import json, os, sys, urllib.request, urllib.error


class ProviderUnavailable(Exception):
    """Raised when the provider endpoint can't be reached (e.g. provider not running).

    Carries a human-readable message so the agent can surface it to the user
    without a raw socket/winsock traceback.
    """
    pass


# A browser-like UA is required by edge providers fronted by Cloudflare
# (e.g. opencode.ai), which reject the default urllib UA with a 403 / error
# code 1010 before the request ever reaches the API. Harmless everywhere else.
_UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Mech/1.0"


def _post(url, payload, headers=None, timeout=120):
    data = json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(url, data=data, method="POST")
    req.add_header("Content-Type", "application/json")
    req.add_header("User-Agent", _UA)
    req.add_header("Accept", "application/json")
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError:
        # An HTTP error means the endpoint IS reachable — let callers handle it.
        raise
    except urllib.error.URLError as e:
        # Connection refused / DNS / timeout -> the provider isn't reachable.
        raise ProviderUnavailable(str(getattr(e, "reason", e))) from e


def _norm_openai_tool_calls(message):
    """Pull tool_calls out of an OpenAI-style assistant message -> our shape."""
    calls = []
    for tc in (message.get("tool_calls") or []):
        fn = tc.get("function") or {}
        raw = fn.get("arguments")
        args = _parse_args(raw)
        calls.append({
            "id": tc.get("id") or f"call_{len(calls)}",
            "name": fn.get("name"),
            "args": args,
        })
    return calls


def _parse_args(raw):
    """Tool-call arguments come back as a JSON string; parse defensively."""
    if isinstance(raw, dict):
        return raw
    if not raw:
        return {}
    try:
        parsed = json.loads(raw)
        return parsed if isinstance(parsed, dict) else {"value": parsed}
    except Exception:
        return {"_raw": raw}


# ---- vision / attachment shaping ---------------------------------------

def _split_attachments(m):
    """Pull image data-URLs out of a message's `attachments` list."""
    images = []
    for a in (m.get("attachments") or []):
        if isinstance(a, dict) and a.get("kind") == "image" and a.get("data"):
            images.append(a["data"])
    return images


def _openai_multimodal(messages):
    """Convert user messages with image attachments into OpenAI vision shape.

    content becomes [{type:text}, {type:image_url}, ...]. Messages without
    images pass through with the attachments key stripped.
    """
    out = []
    for m in messages:
        if not isinstance(m, dict):
            out.append(m)
            continue
        images = _split_attachments(m)
        if not images or m.get("role") != "user":
            out.append({k: v for k, v in m.items() if k != "attachments"})
            continue
        parts = []
        text = m.get("content") or ""
        if text:
            parts.append({"type": "text", "text": text})
        for url in images:
            parts.append({"type": "image_url", "image_url": {"url": url}})
        out.append({"role": "user", "content": parts})
    return out

def chat(provider, messages, tools=None, timeout=120, effort=None):
    """Send messages, return {content, tool_calls}.

    provider = dict from config.active_provider().
    tools    = OpenAI-format tool schemas (or None to disable native calling).
    effort   = optional 'low'|'medium'|'high' reasoning effort hint, forwarded
               to providers that understand `reasoning_effort` (ignored else).
    """
    name = provider.get("name", "proxy")
    base = provider.get("base_url", "").rstrip("/")
    model = provider.get("model", "")
    key = provider.get("api_key", "")

    # proxy + api_key + keyed providers (opencode-zen, openrouter, ...) share the
    # OpenAI-compatible /chat/completions shape. Guard against a doubled /v1 when
    # the configured base_url already ends in /v1 (e.g. opencode.ai/zen/v1).
    suffix = "/chat/completions" if base.endswith("/v1") else "/v1/chat/completions"
    url = f"{base}{suffix}"
    headers = {}
    if key:
        headers["Authorization"] = f"Bearer {key}"
    # OpenRouter wants app-attribution headers (HTTP-Referer + X-Title) for
    # ranking and to avoid the occasional anti-abuse rejection. Harmless on
    # every other OpenAI-compatible endpoint, so we add them whenever the
    # provider looks like OpenRouter.
    if name == "openrouter" or "openrouter.ai" in base:
        headers.setdefault("HTTP-Referer", "https://github.com/mech-agent")
        headers.setdefault("X-Title", "Mech")
    msgs = _openai_multimodal(messages)
    payload = {"model": model, "messages": msgs, "temperature": 0.4}
    if tools:
        payload["tools"] = tools
        payload["tool_choice"] = "auto"
    if effort in ("low", "medium", "high"):
        payload["reasoning_effort"] = effort
    try:
        out = _post(url, payload, headers=headers, timeout=timeout)
    except urllib.error.HTTPError as e:
        # Some proxies reject the optional params (`tools`, `reasoning_effort`)
        # with 400/422 — strip them and retry so the agent can still fall back
        # to the text protocol and a plain completion.
        if e.code in (400, 422):
            payload.pop("tools", None)
            payload.pop("tool_choice", None)
            payload.pop("reasoning_effort", None)
            out = _post(url, payload, headers=headers, timeout=timeout)
        else:
            raise
    except ProviderUnavailable as e:
        raise ProviderUnavailable(
            f"The model endpoint at {base} isn't reachable ({e}). "
            f"Check that the provider is running."
        ) from e
    choices = out.get("choices") or []
    if not choices:
        return {"content": "", "tool_calls": []}
    msg = choices[0].get("message") or {}
    return {
        "content": msg.get("content", "") or "",
        "tool_calls": _norm_openai_tool_calls(msg),
    }


def health(provider, timeout=5):
    """Lightweight reachability check for the active provider's base_url."""
    base = provider.get("base_url", "").rstrip("/")
    try:
        req = urllib.request.Request(base, method="GET")
        with urllib.request.urlopen(req, timeout=timeout):
            return True
    except urllib.error.HTTPError:
        # an HTTP error still means the endpoint is reachable
        return True
    except Exception:
        return False


def _get(url, headers=None, timeout=15):
    req = urllib.request.Request(url, method="GET")
    req.add_header("User-Agent", _UA)
    req.add_header("Accept", "application/json")
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return json.loads(resp.read().decode("utf-8"))


# Maps a model id -> human-friendly display label, populated by _extract_models.
# The proxy returns entries like {"slug":"gpt-5-4","label":"OpenAI GPT-5.5"};
# we send the slug to the backend but want to SHOW the label in the picker.
MODEL_LABELS = {}


def _extract_models(data):
    """Pull model ids out of varied provider shapes.

    Handles OpenAI-style {data:[{id}]}, Ollama {models:[{name}]}, the local
    proxy {models:[{slug,label}]}, and bare string lists. Display labels (when
    present) are recorded in MODEL_LABELS keyed by the id that gets returned.
    """
    if isinstance(data, dict):
        # Try common top-level list keys: OpenAI uses "data", Ollama and the
        # local proxy use "models". Fall back through them in order.
        items = data.get("data")
        if items is None:
            items = data.get("models")
        if items is None:
            items = []
    else:
        items = data
    if isinstance(items, dict):
        items = items.get("models") or items.get("data") or []
    models = []
    for it in (items or []):
        if isinstance(it, dict):
            # slug is the proxy's id; id/name/model cover OpenAI & Ollama.
            mid = it.get("id") or it.get("slug") or it.get("name") or it.get("model")
            if mid:
                label = it.get("label") or it.get("name")
                if label and label != mid:
                    MODEL_LABELS[mid] = label
                models.append(mid)
        elif isinstance(it, str):
            models.append(it)
    # de-dupe while preserving order
    seen = set()
    return [m for m in models if not (m in seen or seen.add(m))]


def list_models(provider, timeout=15):
    """Fetch available models from the provider.

    Tries `<base>/models` first, then `<base>/v1/models`. If both fail, returns
    a structured result with a clear error so the UI can tell the user.

    Returns: {ok: bool, models: [str], endpoint: str|None, error: str|None}
    """
    base = provider.get("base_url", "").rstrip("/")
    key = provider.get("api_key", "")
    headers = {"Authorization": f"Bearer {key}"} if key else {}

    # Build the candidate paths in priority order, avoiding a duplicate when the
    # base already ends in /v1 (e.g. api.openai.com/v1).
    paths = ["/models"]
    if not base.endswith("/v1"):
        paths.append("/v1/models")

    tried = []
    for path in paths:
        url = base + path
        try:
            data = _get(url, headers=headers, timeout=timeout)
            models = _extract_models(data)
            if models:
                return {"ok": True, "models": models, "endpoint": url, "error": None}
            tried.append(f"{path} -> reachable but returned no models")
        except urllib.error.HTTPError as e:
            tried.append(f"{path} -> HTTP {e.code}")
        except urllib.error.URLError as e:
            tried.append(f"{path} -> unreachable ({e.reason})")
        except Exception as e:
            tried.append(f"{path} -> {type(e).__name__}: {e}")

    return {
        "ok": False,
        "models": [],
        "endpoint": None,
        "error": f"Couldn't load models from {base}. Tried: " + "; ".join(tried),
    }


# Localhost ports where OpenAI-compatible proxies / local model servers
# commonly listen. Scanned in priority order on launch to (re)discover a
# reachable proxy. 8000 is Mech's default proxy port, so it's first.
PROXY_SCAN_PORTS = [8000, 8080, 1234, 5000, 3000, 8001]


def _probe_proxy(base_url, timeout=1):
    """Return True if base_url looks like a live OpenAI-compatible proxy.

    A proxy counts as healthy if it answers a models query on either
    `/models` or `/v1/models` with at least one model. Uses the existing
    list_models() logic so discovery and runtime use the exact same check.
    """
    prov = {"name": "proxy", "base_url": base_url, "api_key": ""}
    try:
        res = list_models(prov, timeout=timeout)
        return bool(res.get("ok") and res.get("models"))
    except Exception:
        return False


def discover_proxies(hosts=None, ports=None, timeout=2):
    """Scan localhost (by default) for live OpenAI-compatible proxies.

    Returns a list of healthy base_urls in scan order (priority order), so the
    first entry is the preferred proxy. Empty list means none were found.
    """
    hosts = hosts or ["127.0.0.1"]
    ports = ports or PROXY_SCAN_PORTS
    found = []
    for host in hosts:
        for port in ports:
            base = f"http://{host}:{port}"
            if base in found:
                continue
            if _probe_proxy(base, timeout=timeout):
                found.append(base)
    return found


def _pick_live_fallback(providers_cfg):
    """Pick a usable non-proxy provider to fall back to when no proxy exists.

    Preference order:
      1. any provider that has both a base_url and a non-empty api_key (a real
         API the user configured).
    Returns the provider NAME, or None if nothing usable is configured.
    """
    # 1. first keyed provider with a base_url wins — the user's API takes
    #    priority over a local install.
    for name, prov in providers_cfg.items():
        if name in ("proxy",):
            continue
        if isinstance(prov, dict) and prov.get("base_url") and prov.get("api_key"):
            return name
    return None


def autodetect_proxy(cfg, timeout=2):
    """Re-scan for proxies on launch and update cfg's proxy base_url in place.

    Behaviour:
      1. If the currently configured proxy base_url is already live, keep it.
      2. Otherwise scan PROXY_SCAN_PORTS on localhost and adopt the first
         healthy proxy found, rewriting cfg['providers']['proxy']['base_url'].
      3. If nothing is found, leave the config untouched.

    Returns: {"changed": bool, "base_url": str|None, "found": [str]}
    Never raises — a scan failure must not block launch.
    """
    try:
        providers_cfg = cfg.get("providers", {}) or {}
        proxy = providers_cfg.get("proxy")
        if not isinstance(proxy, dict):
            return {"changed": False, "base_url": None, "found": []}

        current = (proxy.get("base_url") or "").rstrip("/")

        # 1. Keep the configured proxy if it's already answering.
        if current and _probe_proxy(current, timeout=timeout):
            return {"changed": False, "base_url": current, "found": [current]}

        # 2. Re-scan localhost for a live proxy.
        found = discover_proxies(timeout=timeout)
        if found:
            picked = found[0]
            changed = picked.rstrip("/") != current
            proxy["base_url"] = picked
            if changed:
                print(f"[proxy-scan] adopted live proxy {picked} "
                      f"(was {current or 'unset'})")
            return {"changed": changed, "base_url": picked, "found": found}

        # 3. Nothing found. If the proxy is the ACTIVE provider, switching to it
        #    would dead-end every chat turn on a refused connection. Fall back to
        #    the first OTHER provider that looks usable (any provider
        #    with an api_key) so Mech stays alive instead of exploding when no
        #    proxy is detected. The proxy config itself is left untouched.
        active = cfg.get("provider")
        if active == "proxy":
            fallback = _pick_live_fallback(providers_cfg)
            if fallback:
                print(f"[proxy-scan] no live proxy found; active provider was "
                      f"'proxy', falling back to '{fallback}' so chats still work.")
                cfg["provider"] = fallback
                return {"changed": True, "base_url": current or None,
                        "found": [], "fellback_to": fallback}
        print("[proxy-scan] no live proxy found on localhost "
              f"(scanned ports {PROXY_SCAN_PORTS}); keeping {current or 'unset'}")
        return {"changed": False, "base_url": current or None, "found": []}
    except Exception as e:
        print(f"[proxy-scan] skipped due to error: {e}")
        return {"changed": False, "base_url": None, "found": []}


def list_models_with_fallback(cfg, timeout=15):
    """List models from the active provider; if it yields none, fall back to proxy.

    Order tried: active provider -> proxy -> api_key. The first provider that
    returns a non-empty model list wins, and the result is tagged with which
    provider it came from so the UI / set-model can route correctly. If every
    provider comes up empty, the active provider's (informative) error is kept.

    Returns: {ok, models, endpoint, error, provider}
    """
    active_name = cfg.get("provider", "proxy")
    providers_cfg = cfg.get("providers", {}) or {}

    # When the active provider is a keyed/API provider (has an api_key), the user
    # explicitly chose an API model — never silently fall back to a local
    # install that won't have that model.
    active_prov = providers_cfg.get(active_name, {}) or {}
    active_is_api = bool(active_prov.get("api_key")) and active_name not in ("proxy",)

    # If user chose an API provider, don't silently fall back to proxy —
    # only try other keyed providers. If proxy is active, try api_key next.
    fallback_pool = ["api_key"] if active_is_api else ["proxy", "api_key"]

    # Try active first, then the remaining providers (proxy before api_key).
    order = [active_name] + [n for n in fallback_pool
                             if n != active_name and n in providers_cfg]

    first_error = None
    for name in order:
        prov = dict(providers_cfg.get(name, {}))
        if not prov.get("base_url"):
            continue
        prov["name"] = name
        # A proxy that's configured but NOT running is the source of the
        # `ECONNREFUSED 127.0.0.1:<port>` error: we'd dial it and the refused
        # connection becomes the surfaced message. Probe first and skip a dead
        # proxy quietly so the next live provider (api_key) is used
        # instead of leaking a raw socket error to the picker.
        if name == "proxy" and not _probe_proxy(prov["base_url"], timeout=2):
            if first_error is None:
                first_error = (f"Proxy at {prov['base_url']} isn't running "
                               f"(skipped); using another provider.")
            continue
        try:
            res = list_models(prov, timeout=timeout)
        except Exception as e:  # list_models shouldn't raise, but stay safe
            res = {"ok": False, "models": [], "endpoint": None, "error": str(e)}
        if res.get("ok") and res.get("models"):
            res["provider"] = name
            if name != active_name:
                res["error"] = (f"{active_name} had no models — showing {name} "
                                f"models instead.")
            return res
        if first_error is None:
            first_error = res.get("error")

    return {
        "ok": False,
        "models": [],
        "endpoint": None,
        "error": first_error or "No models available from any configured provider.",
        "provider": active_name,
    }


def list_models_grouped(cfg, timeout=15):
    """List models from EVERY configured provider, grouped.

    Unlike list_models_with_fallback (which returns one winning flat list), this
    returns one group per provider so the UI can render headers like:

        -- Proxy --
        gpt-4o-mini
        -- API Key --
        gpt-4o

    A provider that's empty or unreachable still appears, carrying its own error
    string instead of being dropped. The active provider is listed first.

    Returns:
      {
        "ok": bool,                 # True if ANY group has models
        "active": str,              # the active provider name
        "groups": [
          {"provider": str, "label": str, "ok": bool,
           "models": [str], "error": str|None}
        ],
      }
    """
    active_name = cfg.get("provider", "proxy")
    providers_cfg = cfg.get("providers", {}) or {}

    # Stable, friendly labels for the group headers.
    labels = {"proxy": "Proxy", "api_key": "API Key"}

    # Active provider first, then the rest.
    candidates = ("proxy", "api_key")
    rest = [n for n in candidates
            if n != active_name and n in providers_cfg]
    order = ([active_name] if active_name in providers_cfg else []) + rest
    # Include any other providers the user may have added.
    for n in providers_cfg:
        if n in order:
            continue
        order.append(n)

    groups = []
    any_models = False
    for name in order:
        prov = dict(providers_cfg.get(name, {}))
        prov["name"] = name
        if not prov.get("base_url"):
            groups.append({
                "provider": name,
                "label": labels.get(name, name.title()),
                "ok": False,
                "models": [],
                "error": "No base_url configured for this provider.",
            })
            continue
        if name == "proxy" and not _probe_proxy(prov["base_url"], timeout=2):
            groups.append({
                "provider": name,
                "label": labels.get(name, name.title()),
                "ok": False,
                "models": [],
                "error": f"Proxy at {prov['base_url']} isn't running.",
            })
            continue
        try:
            res = list_models(prov, timeout=timeout)
        except Exception as e:
            res = {"ok": False, "models": [], "error": str(e)}
        models = res.get("models") or []
        if models:
            any_models = True
        display = {m: MODEL_LABELS.get(m, m) for m in models}
        groups.append({
            "provider": name,
            "label": labels.get(name, name.title()),
            "ok": bool(res.get("ok") and models),
            "models": models,
            "display": display,
            "error": res.get("error"),
        })

    return {"ok": any_models, "active": active_name, "groups": groups}


def _validate_model(provider, model, timeout=8):
    """Test if a model is actually usable by sending a minimal chat request.

    Returns (ok: bool, error: str|None). Catches expired/removed models,
    deprecated endpoints, auth failures, and model-not-found errors.
    """
    base = provider.get("base_url", "").rstrip("/")
    key = provider.get("api_key", "")
    suffix = "/chat/completions" if base.endswith("/v1") else "/v1/chat/completions"
    url = f"{base}{suffix}"
    headers = {"Content-Type": "application/json", "Accept": "application/json"}
    if key:
        headers["Authorization"] = f"Bearer {key}"
    payload = {
        "model": model,
        "messages": [{"role": "user", "content": "hi"}],
        "max_tokens": 1,
    }
    data = json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(url, data=data, method="POST")
    req.add_header("User-Agent", _UA)
    for k, v in headers.items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            body = json.loads(resp.read().decode("utf-8"))
            # Check if we got a valid response with choices
            choices = body.get("choices") or []
            if choices:
                return True, None
            return False, "Empty response from model"
    except urllib.error.HTTPError as e:
        try:
            err_body = json.loads(e.read().decode("utf-8"))
            err_msg = err_body.get("error", {}).get("message", str(e))
        except Exception:
            err_msg = str(e)
        # Common expired/removed model patterns
        if any(kw in err_msg.lower() for kw in [
            "model_not_found", "model does not exist", "deprecated",
            "removed", "not available", "invalid model", "unknown model",
            "does not support", "no longer available", "expired",
        ]):
            return False, err_msg
        # 401/403 are auth errors, not model errors — model might be fine
        if e.code in (401, 403):
            return True, None
        return False, err_msg
    except Exception as e:
        # Connection errors etc — model might be fine, just network issue
        return True, None


def filter_valid_models(provider, models, timeout=8):
    """Filter a model list to only those that respond to a minimal probe.

    Returns {valid: [str], invalid: [{model, error}]}.
    Skips validation for models that look like they're obviously local/custom
    (e.g. contain ':' or start with 'local/').
    """
    valid = []
    invalid = []
    for m in models:
        # Skip validation for obviously local/custom models
        if ":" in m or m.startswith("local/") or m.startswith("custom/"):
            valid.append(m)
            continue
        ok, err = _validate_model(provider, m, timeout=timeout)
        if ok:
            valid.append(m)
        else:
            invalid.append({"model": m, "error": err})
    return {"valid": valid, "invalid": invalid}
