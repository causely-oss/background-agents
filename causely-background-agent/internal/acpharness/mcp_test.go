package acpharness

import "testing"

func TestDecodeRejectsBadConfig(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`{"agent":{"model":`, `{"agent":{"unknown_field":1}}`, `{"runtime":{}}`} {
		if _, err := DecodeAgentConfig([]byte(raw)); err == nil {
			t.Fatalf("%s: expected decode error", raw)
		}
	}
}

func TestMCPServerName(t *testing.T) {
	t.Parallel()
	used := map[string]bool{}
	for _, tc := range []struct{ url, want string }{
		{"https://api.causely.app/mcp", "causely"},
		{"https://mcp.causely.app/mcp", "causely_2"},
		{"http://causely-mcp.causely.svc.cluster.local:8080/mcp", "causely_mcp"},
		{"http://10.0.0.7:9000/mcp", "mcp_10"},
	} {
		got, err := MCPServerName(tc.url, func(n string) bool { return used[n] })
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.url, got, tc.want)
		}
		used[got] = true
	}
	if _, err := MCPServerName("file:///etc/passwd", func(string) bool { return false }); err == nil {
		t.Fatal("expected non-http URL to be rejected")
	}
}
