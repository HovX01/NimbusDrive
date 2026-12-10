package config

import (
	"strings"
	"testing"
)

func TestNormalizeNetworkList(t *testing.T) {
	out, err := normalizeNetworkList("NIMBUS_IP_ALLOWLIST", []string{"203.0.113.10", "192.168.1.77/24", " 2001:db8::5 ", ""})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"203.0.113.10", "192.168.1.0/24", "2001:db8::5"}
	if strings.Join(out, ",") != strings.Join(want, ",") {
		t.Fatalf("normalized = %v, want %v", out, want)
	}
	if _, err := normalizeNetworkList("NIMBUS_IP_BLOCKLIST", []string{"999.1.1.1"}); err == nil || !strings.Contains(err.Error(), "NIMBUS_IP_BLOCKLIST") {
		t.Fatalf("bad ip should name the env var, got %v", err)
	}
}
