//go:build !windows

package main

func ensureServiceForOpen(openOptions) error {
	return nil
}
