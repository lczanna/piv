package server

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func localOnlyHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := validateLocalHTTPRequest(r); err != nil {
			http.Error(w, "Piv only accepts same-machine requests", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func validateLocalOnlyListenAddr(addr string) error {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("invalid local listen address %q: %w", addr, err)
	}
	if !isLoopbackHTTPHost(host) {
		return fmt.Errorf("Piv is local-only; refusing to listen on %q", addr)
	}
	return nil
}

func validateLocalHTTPRequest(r *http.Request) error {
	if r == nil {
		return fmt.Errorf("missing request")
	}
	if !isLoopbackRemoteAddr(r.RemoteAddr) {
		return fmt.Errorf("remote address is not loopback: %s", r.RemoteAddr)
	}
	if !isLoopbackRequestHost(r.Host) {
		return fmt.Errorf("request host is not loopback: %s", r.Host)
	}
	return validateLocalBrowserOrigin(r)
}

func validateLocalBrowserOrigin(r *http.Request) error {
	if r == nil {
		return fmt.Errorf("missing request")
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
		if fetchSite != "" && fetchSite != "none" && fetchSite != "same-origin" {
			return fmt.Errorf("browser fetch site is not same-origin: %s", fetchSite)
		}
		return nil
	}
	if !isSameLoopbackOrigin(origin, r.Host) {
		return fmt.Errorf("origin is not the same local endpoint: %s", origin)
	}
	return nil
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	return isLoopbackHTTPHost(host)
}

func isLoopbackRequestHost(hostport string) bool {
	host := strings.TrimSpace(hostport)
	if host == "" {
		return false
	}
	if splitHost, _, err := net.SplitHostPort(host); err == nil {
		host = splitHost
	}
	return isLoopbackHTTPHost(host)
}

func isLoopbackOrigin(origin string) bool {
	parsed, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || parsed == nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	return isLoopbackHTTPHost(parsed.Hostname())
}

func isSameLoopbackOrigin(origin string, requestHost string) bool {
	parsed, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || parsed == nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	if !isLoopbackHTTPHost(parsed.Hostname()) || !isLoopbackRequestHost(requestHost) {
		return false
	}
	return strings.EqualFold(canonicalHostPort(parsed.Host), canonicalHostPort(requestHost))
}

func canonicalHostPort(hostport string) string {
	host := strings.TrimSpace(hostport)
	port := ""
	if splitHost, splitPort, err := net.SplitHostPort(host); err == nil {
		host = splitHost
		port = splitPort
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip != nil {
		host = ip.String()
	}
	if port == "" {
		return strings.ToLower(host)
	}
	return strings.ToLower(host) + ":" + port
}

func isLoopbackHTTPHost(host string) bool {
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

func setCORSHeaders(w http.ResponseWriter, r *http.Request) {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && isSameLoopbackOrigin(origin, r.Host) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
	}
	w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "*")
}
