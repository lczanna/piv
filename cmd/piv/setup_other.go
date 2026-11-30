//go:build !windows

package main

import "fmt"

func runSetupImpl(_ setupOptions) error {
	return fmt.Errorf("setup is only supported on Windows")
}

func isSetupExecutable() bool {
	return false
}
