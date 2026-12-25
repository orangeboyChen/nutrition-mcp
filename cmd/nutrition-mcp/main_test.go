package main

import (
	"os"
	"strings"
	"testing"
)

// Exercise the same configuration and bearer gate used by HTTP write tools.
// An invalid address stops startup before a socket can accept requests.
func TestDiaryServerStartup(t *testing.T) {
	saved := os.Args
	defer func() { os.Args = saved }()
	os.Args = []string{"nutrition-mcp", "version"}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	os.Args = os.Args[:1]
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("SESSION_DB_PATH", "")
	t.Setenv("LISTEN_ADDR", "127.0.0.1:bad:port")
	t.Setenv("UPSTREAM_USERNAME", "example")
	t.Setenv("UPSTREAM_PASSWORD", "fixture-password")
	t.Setenv("UPSTREAM_DEVICE_TOKEN", "")
	t.Setenv("UPSTREAM_HEADERS_JSON", "")
	for _, test := range []struct{ bearer, expected string }{
		{"", "MCP_BEARER_TOKEN"},
		{"fixture-password", "separate MCP"},
		{"fixture-bearer", "HTTP listener failed"},
	} {
		t.Setenv("MCP_BEARER_TOKEN", test.bearer)
		if err := run(); err == nil || !strings.Contains(err.Error(), test.expected) {
			t.Fatalf("expected %s", test.expected)
		}
	}
	t.Setenv("UPSTREAM_USERNAME", "")
	if err := run(); err == nil || !strings.Contains(err.Error(), "UPSTREAM_USERNAME") {
		t.Fatal("missing account accepted")
	}
}
