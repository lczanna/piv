//go:build !windows

package main

import "fmt"

func runInstallImpl(installOptions) error {
	return fmt.Errorf("piv install is only supported on Windows")
}

func runUninstallImpl() error {
	return fmt.Errorf("piv uninstall is only supported on Windows")
}
