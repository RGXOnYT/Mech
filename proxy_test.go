package mech

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The default proxy port spells MECH in A1Z26: M=13, E=5, C=3, H=8.
func TestProxyPortSpellsMECH(t *testing.T) {
	if ProxyPort != 13538 {
		t.Fatalf("ProxyPort = %d, want 13538 (M=13, E=5, C=3, H=8)", ProxyPort)
	}
	if !strings.Contains(DefaultProxyURL, "13538") {
		t.Fatalf("DefaultProxyURL = %q, want it to carry port 13538", DefaultProxyURL)
	}
	if got := normalizeProxyURL("on"); got != DefaultProxyURL {
		t.Errorf("normalizeProxyURL(on) = %q, want %q", got, DefaultProxyURL)
	}
}

func TestNormalizeProxyURL(t *testing.T) {
	cases := map[string]string{
		"":                        "",
		"   ":                     "",
		"off":                     "",
		"OFF":                     "",
		"none":                    "",
		"direct":                  "",
		"0":                       "",
		"false":                   "",
		"no":                      "",
		"on":                      DefaultProxyURL,
		"1":                       DefaultProxyURL,
		"true":                    DefaultProxyURL,
		"yes":                     DefaultProxyURL,
		"default":                 DefaultProxyURL,
		"8080":                    "http://127.0.0.1:8080",
		"13538":                   DefaultProxyURL,
		"proxy.local:3128":        "http://proxy.local:3128",
		"http://127.0.0.1:13538/": "http://127.0.0.1:13538",
		"socks5://127.0.0.1:1080": "socks5://127.0.0.1:1080",
	}
	for raw, want := range cases {
		if got := normalizeProxyURL(raw); got != want {
			t.Errorf("normalizeProxyURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestProxyURLFromEnvironment(t *testing.T) {
	t.Setenv("MECH_PROXY", "on")
	if got := ProxyURL(); got != DefaultProxyURL {
		t.Errorf("ProxyURL() with MECH_PROXY=on = %q, want %q", got, DefaultProxyURL)
	}
	a := NewApp(NewFakeRuntime(), nil, "proj")
	if snap := a.Snapshot(); snap.Proxy != DefaultProxyURL {
		t.Errorf("snapshot.Proxy = %q, want %q", snap.Proxy, DefaultProxyURL)
	}

	t.Setenv("MECH_PROXY", "off")
	if got := ProxyURL(); got != "" {
		t.Errorf("ProxyURL() with MECH_PROXY=off = %q, want direct", got)
	}
	if snap := a.Snapshot(); snap.Proxy != "" {
		t.Errorf("snapshot.Proxy with proxy off = %q, want empty", snap.Proxy)
	}
}

func TestNewHTTPClientUsesMECHProxy(t *testing.T) {
	t.Setenv("MECH_PROXY", "on")
	c := NewHTTPClient(3 * time.Second)
	if c.Timeout != 3*time.Second {
		t.Errorf("timeout = %v, want 3s", c.Timeout)
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", c.Transport)
	}
	if tr.Proxy == nil {
		t.Fatal("transport has no proxy function")
	}
	req, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	u, err := tr.Proxy(req)
	if err != nil {
		t.Fatalf("proxy func: %v", err)
	}
	if u == nil {
		t.Fatal("proxy func returned nil, want the MECH proxy")
	}
	if u.Scheme != "http" || u.Host != "127.0.0.1:13538" {
		t.Errorf("proxy URL = %s, want http://127.0.0.1:13538", u)
	}

	// A custom port is honoured.
	t.Setenv("MECH_PROXY", "8080")
	c = NewHTTPClient(time.Second)
	tr = c.Transport.(*http.Transport)
	u, err = tr.Proxy(req)
	if err != nil {
		t.Fatalf("proxy func (port): %v", err)
	}
	if u == nil || u.Host != "127.0.0.1:8080" {
		t.Errorf("proxy URL = %v, want http://127.0.0.1:8080", u)
	}

	// A full URL keeps its scheme.
	t.Setenv("MECH_PROXY", "socks5://127.0.0.1:1080")
	c = NewHTTPClient(time.Second)
	tr = c.Transport.(*http.Transport)
	u, err = tr.Proxy(req)
	if err != nil {
		t.Fatalf("proxy func (url): %v", err)
	}
	want, _ := url.Parse("socks5://127.0.0.1:1080")
	if u == nil || u.String() != want.String() {
		t.Errorf("proxy URL = %v, want %v", u, want)
	}
}
