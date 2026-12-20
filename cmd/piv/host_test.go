package main

import "testing"

func TestNormalizeLoopbackHost(t *testing.T) {
	for _, host := range []string{"", "127.0.0.1", "localhost", "::1"} {
		if _, err := normalizeLoopbackHost(host); err != nil {
			t.Fatalf("expected %q to be allowed: %v", host, err)
		}
	}
	for _, host := range []string{"0.0.0.0", "192.168.1.10", "example.com"} {
		if _, err := normalizeLoopbackHost(host); err == nil {
			t.Fatalf("expected %q to be rejected", host)
		}
	}
}

func TestEndpointHostPrefersLiteralLoopback(t *testing.T) {
	if got := endpointHost("localhost"); got != "127.0.0.1" {
		t.Fatalf("expected localhost endpoint to become 127.0.0.1, got %q", got)
	}
	if got := endpointHost("::1"); got != "[::1]" {
		t.Fatalf("expected IPv6 loopback endpoint to be bracketed, got %q", got)
	}
}
