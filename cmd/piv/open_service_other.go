//go:build !windows

package main

func ensureServiceForOpen(openOptions) error {
	return nil
}

func launchConnectedWorkbook(openOptions) (bool, error) {
	return false, nil
}
