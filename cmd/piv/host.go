package main

import (
	"fmt"
	"net"
	"strings"
)

func endpointHost(bindHost string) string {
	host := strings.TrimSpace(bindHost)
	switch host {
	case "", "localhost", "127.0.0.1":
		return "127.0.0.1"
	case "::1":
		return "[::1]"
	default:
		return host
	}
}

func normalizeLoopbackHost(host string) (string, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "127.0.0.1", nil
	}
	if isLoopbackHost(host) {
		return host, nil
	}
	return "", fmt.Errorf("Piv is local-only; refusing non-loopback host %q", host)
}

func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
