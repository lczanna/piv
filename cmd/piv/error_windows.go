//go:build windows

package main

var procGetConsoleWindow = setupKernel.NewProc("GetConsoleWindow")

func showCommandError(err error) {
	if err == nil || hasConsoleWindow() {
		return
	}
	setupMessageBox(
		"Piv Action Failed",
		"Piv could not complete the requested action.\n\n"+err.Error(),
		setupMessageOK|setupMessageIconError,
	)
}

func hasConsoleWindow() bool {
	window, _, _ := procGetConsoleWindow.Call()
	return window != 0
}
