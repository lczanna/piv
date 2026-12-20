//go:build !windows

package main

import "fmt"

func runTrayImpl(_ serviceOptions) error {
	return fmt.Errorf("tray is only supported on Windows")
}
