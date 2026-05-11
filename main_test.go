package main

import (
	"strings"
	"testing"

	kkcomponents "github.com/Kong/sdk-konnect-go/models/components"
)

func TestRewriteYAMLServers(t *testing.T) {
	input := "openapi: 3.0.3\ninfo:\n  title: Example\n  version: 1.0.0\nservers:\n  - url: https://old.example.com\npaths: {}\n"

	rewritten, format, changed, err := rewriteServers(input, []string{"https://proxy.example.com:443", "http://proxy.example.com:80"})
	if err != nil {
		t.Fatalf("rewriteServers() error = %v", err)
	}
	if format != specFormatYAML {
		t.Fatalf("rewriteServers() format = %q, want %q", format, specFormatYAML)
	}
	if !changed {
		t.Fatalf("rewriteServers() changed = false, want true")
	}
	for _, expected := range []string{"- url: https://proxy.example.com:443", "- url: http://proxy.example.com:80"} {
		if !strings.Contains(rewritten, expected) {
			t.Fatalf("rewritten YAML missing %q:\n%s", expected, rewritten)
		}
	}
}

func TestRewriteJSONServers(t *testing.T) {
	input := `{"openapi":"3.1.0","info":{"title":"Example","version":"1.0.0"},"paths":{},"servers":[{"url":"https://old.example.com"}]}`

	rewritten, format, changed, err := rewriteServers(input, []string{"https://proxy.example.com:443"})
	if err != nil {
		t.Fatalf("rewriteServers() error = %v", err)
	}
	if format != specFormatJSON {
		t.Fatalf("rewriteServers() format = %q, want %q", format, specFormatJSON)
	}
	if !changed {
		t.Fatalf("rewriteServers() changed = false, want true")
	}
	if !strings.Contains(rewritten, `"url": "https://proxy.example.com:443"`) {
		t.Fatalf("rewritten JSON missing new server:\n%s", rewritten)
	}
}

func TestRewriteServersNoChange(t *testing.T) {
	input := "openapi: 3.0.3\ninfo:\n  title: Example\n  version: 1.0.0\nservers:\n  - url: https://proxy.example.com:443\npaths: {}\n"

	rewritten, _, changed, err := rewriteServers(input, []string{"https://proxy.example.com:443"})
	if err != nil {
		t.Fatalf("rewriteServers() error = %v", err)
	}
	if changed {
		t.Fatalf("rewriteServers() changed = true, want false")
	}
	if rewritten != input {
		t.Fatalf("rewriteServers() rewrote unchanged input")
	}
}

func TestRewriteServersRejectsNonOAS3(t *testing.T) {
	input := "swagger: '2.0'\ninfo:\n  title: Example\n  version: 1.0.0\npaths: {}\n"

	_, _, _, err := rewriteServers(input, []string{"https://proxy.example.com:443"})
	if err == nil || !strings.Contains(err.Error(), "only OpenAPI 3.x is supported") {
		t.Fatalf("rewriteServers() error = %v, want OpenAPI 3.x error", err)
	}
}

func TestProxyURLsToServers(t *testing.T) {
	servers, err := proxyURLsToServers([]kkcomponents.ProxyURL{
		{Protocol: "https", Host: "proxy.example.com", Port: 443},
		{Protocol: "https", Host: "proxy.example.com", Port: 443},
		{Protocol: "http", Host: "proxy.example.com", Port: 80},
	})
	if err != nil {
		t.Fatalf("proxyURLsToServers() error = %v", err)
	}
	want := []string{"https://proxy.example.com:443", "http://proxy.example.com:80"}
	if !equalStringSlices(servers, want) {
		t.Fatalf("proxyURLsToServers() = %#v, want %#v", servers, want)
	}
}

func TestProxyURLsToServersRejectsEmpty(t *testing.T) {
	_, err := proxyURLsToServers(nil)
	if err == nil || !strings.Contains(err.Error(), "proxy_urls") {
		t.Fatalf("proxyURLsToServers() error = %v, want proxy_urls error", err)
	}
}

func TestParseOptionsRequiresControlPlaneNameWithoutForceServer(t *testing.T) {
	_, err := parseOptions([]string{"--api-name", "example-api"})
	if err == nil || !strings.Contains(err.Error(), "--control-plane-name is required unless --force-server is set") {
		t.Fatalf("parseOptions() error = %v", err)
	}
}

func TestParseOptionsAllowsForceServerWithoutControlPlaneName(t *testing.T) {
	opts, err := parseOptions([]string{"--api-name", "example-api", "--force-server", "https://proxy.example.com:443"})
	if err != nil {
		t.Fatalf("parseOptions() error = %v", err)
	}
	if opts.APIName != "example-api" {
		t.Fatalf("parseOptions() APIName = %q", opts.APIName)
	}
	if len(opts.ForceServers) != 1 || opts.ForceServers[0] != "https://proxy.example.com:443" {
		t.Fatalf("parseOptions() ForceServers = %#v", opts.ForceServers)
	}
}

func TestParseOptionsAcceptsVersionName(t *testing.T) {
	opts, err := parseOptions([]string{"--api-name", "example-api", "--control-plane-name", "payments", "--version-name", "1.0.0"})
	if err != nil {
		t.Fatalf("parseOptions() error = %v", err)
	}
	if opts.VersionName != "1.0.0" {
		t.Fatalf("parseOptions() VersionName = %q", opts.VersionName)
	}
}
