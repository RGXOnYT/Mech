package mech

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// This file holds the tools that go out to the web: a search and a fetch.
//
// Both are reads, so the approval policy treats them as safe. The fetch is
// bounded in size and time, and the search is a plain HTML endpoint — no key,
// no account, nothing to sign up for.

// MaxFetchBytes is how much of a page a fetch keeps.
const MaxFetchBytes = 256 << 10

// FetchTimeout is how long a fetch may take.
const FetchTimeout = 30 * time.Second

// webClient is the client the web tools use.
var webClient = &http.Client{Timeout: FetchTimeout}

// FetchURLs fetches one or more pages and returns their readable text.
func FetchURLs(urls []string) (string, error) {
	if len(urls) == 0 {
		return "", fmt.Errorf("no urls to fetch")
	}
	var b strings.Builder
	for _, raw := range urls {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		body, err := fetchOne(raw)
		fmt.Fprintf(&b, "--- %s ---\n", raw)
		if err != nil {
			fmt.Fprintf(&b, "error: %v\n", err)
			continue
		}
		b.WriteString(body)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// HTTPRequest makes one API-style request — any method, custom headers and
// body — and returns the status line, response headers and the raw body
// (truncated). Unlike fetch, a 4xx/5xx is a successful observation here:
// the body is usually the point.
func HTTPRequest(method, raw string, headers map[string]string, body string) (string, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
	default:
		return "", fmt.Errorf("unsupported method %q", method)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("only http and https links can be fetched")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rdr)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "MechGo/1.0 (+https://github.com/RGXOnYT/Mech)")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := webClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxFetchBytes))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", method, u.Redacted())
	fmt.Fprintf(&b, "HTTP %s\n", resp.Status)
	keys := make([]string, 0, len(resp.Header))
	for k := range resp.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		if i >= 15 {
			break
		}
		fmt.Fprintf(&b, "%s: %s\n", k, truncateRunes(strings.Join(resp.Header[k], ", "), 200))
	}
	b.WriteString("\n")
	b.WriteString(truncateRunes(string(rawBody), 12000))
	return strings.TrimRight(b.String(), "\n"), nil
}

// fetchOne fetches a page and flattens it to text.
func fetchOne(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("only http and https links can be fetched")
	}
	ctx, cancel := context.WithTimeout(context.Background(), FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "MechGo/1.0 (+https://github.com/RGXOnYT/Mech)")
	resp, err := webClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw2, err := io.ReadAll(io.LimitReader(resp.Body, MaxFetchBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return htmlToText(string(raw2)), nil
}

// htmlToText flattens a page to readable text: the script and style blocks
// go, the tags become line breaks, and the entities are decoded.
func htmlToText(page string) string {
	var b strings.Builder
	skip := false
	for i := 0; i < len(page); {
		lt := strings.IndexByte(page[i:], '<')
		if lt < 0 {
			b.WriteString(page[i:])
			break
		}
		b.WriteString(page[i : i+lt])
		tag := page[i+lt:]
		end := strings.IndexByte(tag, '>')
		if end < 0 {
			break
		}
		name := strings.ToLower(strings.TrimSpace(tag[1:end]))
		switch {
		case strings.HasPrefix(name, "script"), strings.HasPrefix(name, "style"),
			strings.HasPrefix(name, "head"), strings.HasPrefix(name, "svg"):
			skip = true
		case strings.HasPrefix(name, "/script"), strings.HasPrefix(name, "/style"),
			strings.HasPrefix(name, "/head"), strings.HasPrefix(name, "/svg"):
			skip = false
		case !skip && (strings.HasPrefix(name, "p") || strings.HasPrefix(name, "br") ||
			strings.HasPrefix(name, "div") || strings.HasPrefix(name, "li") ||
			strings.HasPrefix(name, "h") || strings.HasPrefix(name, "tr")):
			b.WriteString("\n")
		}
		i += lt + end + 1
	}
	text := b.String()
	text = strings.ReplaceAll(text, "&nbsp;", " ")
	text = strings.ReplaceAll(text, "&amp;", "&")
	text = strings.ReplaceAll(text, "&lt;", "<")
	text = strings.ReplaceAll(text, "&gt;", ">")
	text = strings.ReplaceAll(text, "&quot;", "\"")
	text = strings.ReplaceAll(text, "&#39;", "'")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		out = append(out, l)
		if len(out) >= 400 {
			break
		}
	}
	return strings.Join(out, "\n")
}

// WebSearch searches the web and returns the results as a list.
//
// It uses DuckDuckGo's HTML endpoint: no key, no account, and the answers
// come back as title, link and a snippet.
func WebSearch(query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("empty search")
	}
	endpoint := "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query)
	ctx, cancel := context.WithTimeout(context.Background(), FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) MechGo/1.0")
	resp, err := webClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxFetchBytes))
	if err != nil {
		return "", err
	}
	results := parseSearchResults(string(raw))
	if len(results) == 0 {
		return fmt.Sprintf("no results for %q", query), nil
	}
	var b strings.Builder
	for i, r := range results {
		fmt.Fprintf(&b, "%d. %s\n   %s\n   %s\n", i+1, r.title, r.link, r.snippet)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// searchResult is one hit.
type searchResult struct {
	title   string
	link    string
	snippet string
}

// parseSearchResults pulls the results out of the search engine's HTML.
func parseSearchResults(page string) []searchResult {
	var out []searchResult
	parts := strings.Split(page, `class="result__a"`)
	for _, part := range parts[1:] {
		if len(out) >= 10 {
			break
		}
		r := searchResult{}
		// The link: the first href in the part.
		if h := strings.Index(part, `href="`); h >= 0 {
			rest := part[h+6:]
			if end := strings.Index(rest, `"`); end > 0 {
				r.link = htmlUnescape(rest[:end])
			}
		}
		// The title: the text after the link's closing tag.
		if g := strings.Index(part, `>`); g >= 0 {
			rest := part[g+1:]
			if e := strings.Index(rest, "</a>"); e >= 0 {
				r.title = strings.TrimSpace(htmlUnescape(stripTags(rest[:e])))
			}
		}
		// The snippet: the next result__snippet block.
		if s := strings.Index(part, `class="result__snippet"`); s >= 0 {
			rest := part[s:]
			if g := strings.Index(rest, `>`); g >= 0 {
				rest = rest[g+1:]
				if e := strings.Index(rest, "</a>"); e >= 0 {
					r.snippet = strings.TrimSpace(htmlUnescape(stripTags(rest[:e])))
				}
			}
		}
		if r.title == "" && r.link == "" {
			continue
		}
		out = append(out, r)
	}
	return out
}

// stripTags removes the tags from a fragment of HTML.
func stripTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// htmlUnescape decodes the entities a search result carries.
func htmlUnescape(s string) string {
	s = strings.ReplaceAll(s, "&amp;", "&")
	s = strings.ReplaceAll(s, "&lt;", "<")
	s = strings.ReplaceAll(s, "&gt;", ">")
	s = strings.ReplaceAll(s, "&quot;", "\"")
	s = strings.ReplaceAll(s, "&#x27;", "'")
	s = strings.ReplaceAll(s, "&#39;", "'")
	s = strings.ReplaceAll(s, "&nbsp;", " ")
	return s
}

// telegramAPIBase is a var so tests can point send_message at a stub.
var telegramAPIBase = "https://api.telegram.org"

// SendMessage delivers one chat message to telegram (bot token from
// TELEGRAM_BOT_TOKEN, target = chat id — message the bot once first so it
// can reply), or to a Discord/Slack incoming webhook (target = the
// webhook URL). The approval gate asks before every send.
func SendMessage(platform, target, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("empty message text")
	}
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "telegram":
		token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
		if token == "" {
			return "", fmt.Errorf("TELEGRAM_BOT_TOKEN is not set")
		}
		if strings.TrimSpace(target) == "" {
			return "", fmt.Errorf("telegram needs a target chat id")
		}
		body, _ := json.Marshal(map[string]any{"chat_id": target, "text": text})
		return postJSONMessage(telegramAPIBase+"/bot"+token+"/sendMessage", body, "telegram chat "+target)
	case "discord":
		if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
			return "", fmt.Errorf("discord target must be a webhook URL")
		}
		body, _ := json.Marshal(map[string]any{"content": text})
		return postJSONMessage(target, body, "discord webhook")
	case "slack":
		if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
			return "", fmt.Errorf("slack target must be a webhook URL")
		}
		body, _ := json.Marshal(map[string]any{"text": text})
		return postJSONMessage(target, body, "slack webhook")
	default:
		return "", fmt.Errorf("unknown platform %q (telegram, discord, slack)", platform)
	}
}

func postJSONMessage(url string, body []byte, what string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := webClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("%s rejected: HTTP %s: %s", what, resp.Status, truncateRunes(string(raw), 300))
	}
	return "sent to " + what, nil
}
