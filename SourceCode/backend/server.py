"""Mech backend \u2014 a tiny stdlib HTTP server spawned by the Electron main process.

Endpoints:
  GET  /health  -> {\"ok\": bool, \"provider\": str}
  POST /chat    -> {\"content\": str}    body: {\"messages\": [...]}

No third-party dependencies.
"""
import json, sys, argparse
import urllib.request, urllib.error
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from mech import config as cfgmod
from mech import providers
from mech.tools import registry  # noqa: F401  imported for side effects below
import mech.tools  # registers built-in tools on import
from mech.mcp import client as mcp_client
from mech.agent import MechAgent, get_status  # legacy loop, kept as fallback

# Prefer the upgraded reasoning agent (plan-act-check loop, parallel tools,
# retry/backoff, path-jail). If it ever fails to import, fall back to the
# legacy MechAgent so the backend always boots.
try:
    from mech.reason import ReasoningAgent as _Agent
    print("[agent] using ReasoningAgent (upgraded loop)")
except Exception as _e:
    _Agent = MechAgent
    print(f"[agent] ReasoningAgent unavailable ({_e}); using legacy MechAgent")

CONFIG = cfgmod.load()
mcp_client.register_all(CONFIG)
AGENT = _Agent(CONFIG)


def _mask_key(k):
    """Mask an API key, revealing only the last 4 real chars. '' -> not set."""
    if not k:
        return {"set": False, "masked": "", "last4": ""}
    last4 = k[-4:]
    return {"set": True, "masked": "\u2022" * 12 + last4, "last4": last4}


KEY_PROVIDERS = {
    "openai": "OpenAI", "anthropic": "Anthropic", "google": "Google Gemini",
    "azure": "Azure OpenAI", "openrouter": "OpenRouter", "groq": "Groq",
    "mistral": "Mistral", "deepseek": "DeepSeek", "xai": "xAI Grok",
    "cohere": "Cohere", "together": "Together AI", "fireworks": "Fireworks",
    "perplexity": "Perplexity", "bedrock": "Amazon Bedrock",
    "vertex": "Google Vertex AI",
    "opencode-zen": "OpenCode Zen", "opencode-go": "OpenCode Go",
}

# Default OpenAI-compatible base URLs for providers that need one to reach their
# /models + /chat/completions endpoints. Used to seed the config so list_models
# and chat() can route to them once the user adds a key.
PROVIDER_BASE_URLS = {
    "openai": "https://api.openai.com/v1",
    "anthropic": "https://api.anthropic.com/v1",
    "google": "https://generativelanguage.googleapis.com/v1beta/openai",
    "openrouter": "https://openrouter.ai/api/v1",
    "groq": "https://api.groq.com/openai/v1",
    "mistral": "https://api.mistral.ai/v1",
    "deepseek": "https://api.deepseek.com/v1",
    "xai": "https://api.x.ai/v1",
    "cohere": "https://api.cohere.ai/compatibility/v1",
    "together": "https://api.together.xyz/v1",
    "fireworks": "https://api.fireworks.ai/inference/v1",
    "perplexity": "https://api.perplexity.ai",
    "opencode-zen": "https://opencode.ai/zen/v1",
    "opencode-go": "https://opencode.ai/go/v1",
}


def _settings_payload():
    provs = CONFIG.get("providers", {})
    keys_data = cfgmod._load_keys()
    keys = {}
    for pid in KEY_PROVIDERS:
        slot = "api_key" if pid == "openai" else pid
        k = keys_data.get(slot, "") or provs.get(slot, {}).get("api_key", "")
        if k:
            keys[pid] = _mask_key(k)
    proxy_key = keys_data.get("proxy", "") or provs.get("proxy", {}).get("api_key", "")
    return {
        "ok": True,
        "proxyKey": _mask_key(proxy_key),
        "proxyUrl": provs.get("proxy", {}).get("base_url", ""),
        "providerLabels": KEY_PROVIDERS,
        "keys": keys,
    }


def _check_balance():
    """Check the active provider's API key balance. Returns {ok, balance, free_only}."""
    prov = cfgmod.active_provider(CONFIG)
    key = prov.get("api_key", "")
    base = prov.get("base_url", "").rstrip("/")
    name = prov.get("name", "")

    if not key:
        return {"ok": True, "balance": None, "free_only": False}

    # Try OpenAI billing endpoint
    if "openai" in base or name == "openai":
        try:
            url = "https://api.openai.com/v1/dashboard/billing/subscription"
            req = urllib.request.Request(url, headers={
                "Authorization": f"Bearer {key}",
                "Content-Type": "application/json"
            })
            with urllib.request.urlopen(req, timeout=5) as resp:
                data = json.loads(resp.read().decode("utf-8"))
            total = data.get("subscription", {}).get("plan", {}).get("balance", 0)
            return {"ok": True, "balance": total, "free_only": total <= 0}
        except Exception:
            pass

    # Try OpenAI credit grants endpoint (older API)
    if "openai" in base or name == "openai":
        try:
            url = "https://api.openai.com/v1/dashboard/billing/credit_grants"
            req = urllib.request.Request(url, headers={
                "Authorization": f"Bearer {key}",
                "Content-Type": "application/json"
            })
            with urllib.request.urlopen(req, timeout=5) as resp:
                data = json.loads(resp.read().decode("utf-8"))
            total = data.get("total_granted", 0) - data.get("total_used", 0)
            return {"ok": True, "balance": max(0, total), "free_only": total <= 0}
        except Exception:
            pass

    # For other providers, assume non-free if key exists
    return {"ok": True, "balance": None, "free_only": False}


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass  # quiet

    def _send(self, code, obj):
        body = json.dumps(obj).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/health":
            prov = cfgmod.active_provider(CONFIG)
            self._send(200, {"ok": providers.health(prov), "provider": prov.get("name")})
        elif self.path == "/models" or self.path.startswith("/models?"):
            try:
                result = providers.list_models_grouped(CONFIG)
                self._send(200, result)
            except Exception as e:
                self._send(200, {
                    "ok": False, "active": CONFIG.get("provider", "proxy"),
                    "groups": [],
                    "error": f"Could not retrieve models: {e}",
                })
        elif self.path == "/settings" or self.path.startswith("/settings?"):
            self._send(200, _settings_payload())
        elif self.path == "/balance" or self.path.startswith("/balance?"):
            self._send(200, _check_balance())
        elif self.path.startswith("/validate-model?"):
            from urllib.parse import urlparse, parse_qs
            qs = parse_qs(urlparse(self.path).query)
            model = qs.get("model", [""])[0]
            prov_name = qs.get("provider", [""])[0]
            if not model:
                self._send(200, {"ok": False, "error": "no model param"})
                return
            providers_cfg = CONFIG.get("providers", {})
            if prov_name and prov_name in providers_cfg:
                prov = dict(providers_cfg[prov_name])
                prov["name"] = prov_name
            else:
                prov = cfgmod.active_provider(CONFIG)
            ok, err = providers._validate_model(prov, model)
            self._send(200, {"ok": ok, "model": model, "error": err})
        elif self.path == "/status" or self.path.startswith("/status?"):
            self._send(200, {"ok": True, **get_status()})
        else:
            self._send(404, {"error": "not found"})

    def do_POST(self):
        if self.path not in ("/chat", "/set-model", "/settings"):
            self._send(404, {"error": "not found"})
            return
        try:
            length = int(self.headers.get("Content-Length", 0))
            payload = json.loads(self.rfile.read(length) or b"{}")
        except Exception:
            payload = {}
        if self.path == "/set-model":
            model = (payload.get("model") or "").strip()
            if not model:
                self._send(200, {"ok": False, "error": "no model provided"})
                return
            # The picker may have listed models from a fallback provider (e.g.
            # proxy, when the active provider had none). If it tells us which provider the
            # model belongs to, switch the active provider to it; otherwise keep
            # the current active provider. Either way, point that provider at the
            # chosen model — it takes effect on the next chat turn.
            req_provider = (payload.get("provider") or "").strip()
            providers_cfg = CONFIG.setdefault("providers", {})
            if req_provider and req_provider in providers_cfg:
                target = req_provider
                CONFIG["provider"] = target
            else:
                target = CONFIG.get("provider", "proxy")
            providers_cfg.setdefault(target, {})["model"] = model
            cfgmod.save(CONFIG)
            self._send(200, {"ok": True, "provider": target, "model": model})
            return
        if self.path == "/settings":
            provs = CONFIG.setdefault("providers", {})
            # Save API keys to the separate .keys file, not config.json
            if "proxyKey" in payload:
                cfgmod.save_key("proxy", (payload.get("proxyKey") or "").strip())
            if "proxyUrl" in payload:
                url = (payload.get("proxyUrl") or "").strip()
                if url:
                    provs.setdefault("proxy", {})["base_url"] = url
            kmap = payload.get("keys")
            if isinstance(kmap, dict):
                for pid, val in kmap.items():
                    if pid not in KEY_PROVIDERS:
                        continue
                    slot = "api_key" if pid == "openai" else pid
                    cfgmod.save_key(slot, (val or "").strip())
                    # Seed a sensible base_url so list_models/chat can reach the
                    # provider once a key is added (e.g. OpenCode Zen/Go).
                    entry = provs.setdefault(slot, {})
                    if not entry.get("base_url") and pid in PROVIDER_BASE_URLS:
                        entry["base_url"] = PROVIDER_BASE_URLS[pid]
            saved = cfgmod.save(CONFIG)
            resp = _settings_payload()
            resp["saved"] = saved
            self._send(200, resp)
            return
        try:
            messages = payload.get("messages", [])
            options = payload.get("options") or {}
            if not options.get("protocol") and not options.get("toolProtocol"):
                if (options.get("mode") or "agent").lower() != "chat":
                    options["protocol"] = "directive"
            try:
                result = AGENT.chat(messages, options=options)
            except TypeError:
                result = AGENT.chat(messages)
            # If the response indicates a model error, try to recover
            content = result.get("content", "") if isinstance(result, dict) else ""
            if isinstance(content, str) and any(kw in content.lower() for kw in [
                "model_not_found", "model does not exist", "deprecated",
                "removed", "not available", "invalid model", "expired",
            ]):
                # Try switching to a working model from the same provider
                prov = cfgmod.active_provider(CONFIG)
                models_res = providers.list_models(prov, timeout=10)
                working = [m for m in models_res.get("models", [])
                           if m != prov.get("model")]
                if working:
                    fallback = working[0]
                    CONFIG.setdefault("providers", {}).setdefault(
                        prov["name"], {})["model"] = fallback
                    print(f"[chat] model {prov.get('model')} failed, "
                          f"falling back to {fallback}")
                    try:
                        result = AGENT.chat(messages, options=options)
                    except TypeError:
                        result = AGENT.chat(messages)
            self._send(200, result)
        except Exception as e:
            self._send(500, {"content": f"[backend error] {e}"})


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, default=8771)
    args = ap.parse_args()
    srv = ThreadingHTTPServer(("127.0.0.1", args.port), Handler)
    prov = cfgmod.active_provider(CONFIG)
    print(f"Mech backend on 127.0.0.1:{args.port} | provider={prov.get('name')} | tools={len(registry.all_tools())}")
    sys.stdout.flush()
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        srv.shutdown()


if __name__ == "__main__":
    main()
