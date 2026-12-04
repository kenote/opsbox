package sshx

import "testing"

func TestResolveProxy(t *testing.T) {
	cases := map[string]string{
		"":                      "",
		"direct":                "",
		"none":                  "",
		"127.0.0.1:7890":        "socks5://127.0.0.1:7890",
		"socks5://127.0.0.1:1":  "socks5://127.0.0.1:1",
		"http://127.0.0.1:8080": "http://127.0.0.1:8080",
	}
	for in, want := range cases {
		if got := ResolveProxy(in); got != want {
			t.Fatalf("ResolveProxy(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveProxyEnv(t *testing.T) {
	for _, k := range []string{"ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(k, "")
	}
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:8888")
	if got := ResolveProxy("env"); got != "http://127.0.0.1:8888" {
		t.Fatalf("env proxy = %q", got)
	}
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1080")
	if got := ResolveProxy("env"); got != "socks5://127.0.0.1:1080" {
		t.Fatalf("env proxy prefers ALL_PROXY, got %q", got)
	}
}
