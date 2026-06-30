"""Web tools: search (DuckDuckGo HTML) and fetch a URL's text. Stdlib only."""
import re, html, urllib.request, urllib.parse
from .registry import register

_UA = {"User-Agent": "Mozilla/5.0 (Mech agent)"}


def _get(url, timeout=20):
    req = urllib.request.Request(url, headers=_UA)
    with urllib.request.urlopen(req, timeout=timeout) as r:
        charset = r.headers.get_content_charset() or "utf-8"
        return r.read().decode(charset, errors="replace")


@register(
    "web_search", "Search the web and return the top results (title + url + snippet).",
    {"query": "the search query"},
    schema={"query": {"type": "string", "description": "search query"}},
)
def web_search(query):
    url = "https://html.duckduckgo.com/html/?q=" + urllib.parse.quote(query)
    try:
        page = _get(url)
    except Exception as e:
        return f"[error] search failed: {e}"
    results = []
    for m in re.finditer(r'<a[^>]*class="result__a"[^>]*href="([^"]+)"[^>]*>(.*?)</a>', page, re.S):
        href, title = m.group(1), re.sub(r"<[^>]+>", "", m.group(2))
        results.append(f"{html.unescape(title).strip()}\n  {html.unescape(href)}")
        if len(results) >= 6:
            break
    return "\n".join(results) or "(no results)"


@register(
    "web_fetch", "Fetch a URL and return its readable text (HTML stripped).",
    {"url": "the URL to fetch"},
    schema={"url": {"type": "string", "description": "URL to fetch"}},
)
def web_fetch(url):
    try:
        page = _get(url)
    except Exception as e:
        return f"[error] fetch failed: {e}"
    page = re.sub(r"<(script|style)[^>]*>.*?</\1>", " ", page, flags=re.S | re.I)
    text = re.sub(r"<[^>]+>", " ", page)
    text = html.unescape(re.sub(r"\s+", " ", text)).strip()
    return text[:12000] + ("\n…[truncated]" if len(text) > 12000 else "")
