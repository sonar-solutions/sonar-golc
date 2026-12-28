package utils

import "testing"

func TestServerURLEndsInOneSlash(t *testing.T) {
	cases := map[string]string{
		"https://host.example.com":    "https://host.example.com/",
		"https://host.example.com/":   "https://host.example.com/",
		"https://host.example.com//":  "https://host.example.com/",
		"http://host:7990/bitbucket":  "http://host:7990/bitbucket/",
		"http://host:7990/bitbucket/": "http://host:7990/bitbucket/",
	}
	for configured, want := range cases {
		if got := ServerURL(configured); got != want {
			t.Errorf("ServerURL(%q) = %q, want %q", configured, got, want)
		}
	}
}
