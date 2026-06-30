"""Config loader — single config.json at the project root."""
import base64, hashlib, json, os, platform, uuid

_DEFAULTS = {
    "provider": "proxy",
    "providers": {
        "proxy":   {"base_url": "http://127.0.0.1:8000", "model": "gpt-4o-mini"},
        "api_key": {"base_url": "https://api.openai.com/v1", "model": "gpt-4o-mini"},
    },
    "max_tool_iterations": 6,
    "system_prompt": "You are Mech, a clean and capable AI agent.",
    "tools_enabled": True,
    "reason": {
        "jail": False,
        "root": None,
        "max_retries": 2,
        "backoff": 0.6,
        "max_workers": 4,
    },
    "mcp": {"enabled": False, "servers": []},
}


def _root():
    return os.environ.get("MECH_ROOT") or os.path.abspath(
        os.path.join(os.path.dirname(__file__), "..", "..")
    )


def config_path():
    return os.path.join(_root(), "config.json")


def _keys_path():
    return os.path.join(_root(), ".keys")


# --- machine-derived key for XOR obfuscation ---
# Uses hostname + username + MAC address so keys can only be decoded on this machine.
_machine_key = None

def _get_machine_key():
    global _machine_key
    if _machine_key is not None:
        return _machine_key
    parts = [
        platform.node(),                                    # hostname
        os.environ.get("USERNAME") or os.environ.get("USER", ""),
        str(uuid.getnode()),                                # MAC address as int
    ]
    seed = "|".join(parts).encode("utf-8")
    # Derive a 32-byte key from machine identity
    _machine_key = hashlib.sha256(seed).digest()
    return _machine_key


def _xor_bytes(data, key):
    """XOR data with repeating key."""
    klen = len(key)
    return bytes(b ^ key[i % klen] for i, b in enumerate(data))


def _encode_value(plain):
    """Encode a plaintext string: XOR with machine key, then base64."""
    key = _get_machine_key()
    xored = _xor_bytes(plain.encode("utf-8"), key)
    return base64.b64encode(xored).decode("ascii")


def _decode_value(encoded):
    """Decode a base64+XOR encoded string back to plaintext."""
    try:
        key = _get_machine_key()
        raw = base64.b64decode(encoded)
        return _xor_bytes(raw, key).decode("utf-8")
    except Exception:
        return ""


def _load_keys():
    """Load and decode API keys from the .keys file."""
    p = _keys_path()
    if not os.path.exists(p):
        return {}
    try:
        with open(p, "r", encoding="utf-8") as f:
            encoded = json.load(f)
        # Decode each value
        return {k: _decode_value(v) for k, v in encoded.items() if v}
    except Exception:
        return {}


def _save_keys(keys):
    """Encode and save API keys to the .keys file."""
    p = _keys_path()
    try:
        # Encode each value before writing
        encoded = {k: _encode_value(v) for k, v in keys.items() if v}
        with open(p, "w", encoding="utf-8") as f:
            json.dump(encoded, f, indent=2)
        return True
    except Exception as e:
        print(f"[config] failed to write {p}: {e}")
        return False


def load():
    cfg = json.loads(json.dumps(_DEFAULTS))
    p = config_path()
    if os.path.exists(p):
        try:
            with open(p, "r", encoding="utf-8") as f:
                user = json.load(f)
            _merge(cfg, user)
        except Exception as e:
            print(f"[config] failed to read {p}: {e}")
    keys = _load_keys()
    for prov_name, prov_cfg in cfg.get("providers", {}).items():
        if prov_name in keys and keys[prov_name]:
            prov_cfg["api_key"] = keys[prov_name]
        elif "api_key" in prov_cfg:
            prov_cfg.pop("api_key", None)
    return cfg


def save(cfg):
    """Persist the full config to config.json. Returns True on success."""
    p = config_path()
    try:
        cfg_save = json.loads(json.dumps(cfg))
        for prov in cfg_save.get("providers", {}).values():
            prov.pop("api_key", None)
        # Don't write project_root into config.json — it lives in .project_root
        cfg_save.pop("project_root", None)
        with open(p, "w", encoding="utf-8") as f:
            json.dump(cfg_save, f, indent=2)
        return True
    except Exception as e:
        print(f"[config] failed to write {p}: {e}")
        return False


def save_key(provider_name, api_key):
    """Save an API key to the .keys file (encoded)."""
    keys = _load_keys()
    if api_key:
        keys[provider_name] = api_key
    else:
        keys.pop(provider_name, None)
    return _save_keys(keys)


def _merge(base, over):
    for k, v in over.items():
        if isinstance(v, dict) and isinstance(base.get(k), dict):
            _merge(base[k], v)
        else:
            base[k] = v
    return base


def active_provider(cfg):
    name = cfg.get("provider", "proxy")
    prov = dict(cfg.get("providers", {}).get(name, {}))
    prov["name"] = name
    return prov
