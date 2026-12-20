//go:build windows

package main

import (
	_ "embed"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"piv/internal/config"
)

// The command is fixed at build time. Pass the source as data, including
// filenames that contain quotes, spaces or PowerShell metacharacters.
//
//go:embed excel_workbook.ps1
var excelWorkbookScript string

func workbookCommand(opts openOptions, mode string) (*exec.Cmd, error) {
	shell := powershellSystemPath()
	if !filepath.IsAbs(shell) {
		return nil, fmt.Errorf("Windows PowerShell is unavailable")
	}
	if !isLoopbackHost(opts.Host) || opts.Port < 1 || opts.Port > 65535 {
		return nil, fmt.Errorf("expected a local Piv endpoint")
	}
	if mode != "connected" && mode != "fast" {
		return nil, fmt.Errorf("unknown Excel mode %q", mode)
	}
	cmd := exec.Command(shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-STA", "-WindowStyle", "Hidden", "-Command", excelWorkbookScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Env = append(cmd.Environ(), "PIV_OPEN_SOURCE="+opts.FilePath,
		fmt.Sprintf("PIV_OPEN_URL=http://%s:%d/xmla", endpointHost(opts.Host), opts.Port),
		"PIV_OPEN_MODE="+mode)
	return cmd, nil
}

func launchConnectedWorkbook(opts openOptions) (bool, error) {
	mode := config.ExcelMode()
	if mode == "standard" {
		return false, nil
	}
	cmd, err := workbookCommand(opts, mode)
	if err != nil {
		return false, err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return false, fmt.Errorf("Excel automation failed (%w) %s", err, strings.TrimSpace(string(out)))
	}
	return true, nil
}
