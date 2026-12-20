//go:build windows

package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

func ensureServiceForOpen(opts openOptions) error {
	if openServiceHealthy(opts) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	startOpts := installOptions{
		ServiceHost: opts.Host,
		ServicePort: opts.Port,
	}
	pid, err := startTray(exe, startOpts)
	if err != nil {
		return fmt.Errorf("Piv service is not running and could not be started: %w", err)
	}
	if err := waitForTrayHealth(startOpts, pid, 10*time.Second); err != nil {
		return fmt.Errorf("Piv service was started but did not become ready: %w", err)
	}
	return nil
}

func openServiceHealthy(opts openOptions) bool {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	url := fmt.Sprintf("http://%s:%d/health", endpointHost(opts.Host), opts.Port)
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
