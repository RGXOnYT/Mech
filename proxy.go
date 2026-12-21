package mech

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Proxy configuration.
//
// Mech talks to providers directly unless the operator asks for a proxy.
// When one is used, its port spells MECH in A1Z26: M=13, E=5, C=3, H=8, so
// the default endpoint is http://127.0.0.1:13538.
//
// MECH_PROXY selects the endpoint:
//
//	unset / off / none / direct / 0 / false   no proxy
//	on / 1 / true / yes / default             http://127.0.0.1:13538
//	a bare port, e.g. "8080"                  http://127.0.0.1:8080
//	host:port, e.g. "proxy.local:3128"        http://proxy.local:3128
//	a full URL, e.g. "socks5://127.0.0.1:1080" kept as given
const (
	// ProxyPort is MECH in A1Z26 (M=13, E=5, C=3, H=8).
	ProxyPort = 13538
	// DefaultProxyURL is the loopback proxy endpoint on ProxyPort.
	DefaultProxyURL = "http://127.0.0.1:13538"
)

// ProxyURL returns the proxy endpoint Mech should use, or "" for a direct
// connection. It reads MECH_PROXY; with nothing set, Mech stays direct.
func ProxyURL() string {
	return normalizeProxyURL(os.Getenv("MECH_PROXY"))
}

// normalizeProxyURL turns a MECH_PROXY value into a URL, or "" when the
// proxy is off.
func normalizeProxyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	switch strings.ToLower(raw) {
	case "", "off", "none", "direct", "0", "false", "no":
		return ""
	case "on", "1", "true", "yes", "default":
		return DefaultProxyURL
	}
	if strings.Contains(raw, "://") {
		return strings.TrimRight(raw, "/")
	}
	if allDigits(raw) {
		return "http://127.0.0.1:" + raw
	}
	return "http://" + strings.TrimRight(raw, "/")
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// NewHTTPClient builds an HTTP client that routes through MECH_PROXY when it
// is enabled. With no proxy configured it behaves like http.DefaultClient's
// transport (including the usual environment proxy variables).
func NewHTTPClient(timeout time.Duration) *http.Client {
	tr, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Client{Timeout: timeout}
	}
	clone := tr.Clone()
	if raw := ProxyURL(); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			clone.Proxy = http.ProxyURL(u)
		}
	}
	return &http.Client{Timeout: timeout, Transport: clone}
}
