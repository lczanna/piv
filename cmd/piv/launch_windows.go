//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

var procShellExecuteW = shell32.NewProc("ShellExecuteW")

func launchFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("file path is required")
	}
	var directErr error
	if strings.EqualFold(filepath.Ext(path), ".odc") {
		if err := launchODCInExcel(path); err == nil {
			return nil
		} else {
			directErr = err
		}
	}
	if err := shellExecuteFile(path); err != nil {
		if directErr != nil {
			return fmt.Errorf("direct Excel launch failed: %v; ShellExecute fallback failed: %w", directErr, err)
		}
		return err
	}
	return nil
}

func launchODCInExcel(path string) error {
	excel, err := findExcelExecutable()
	if err != nil {
		return err
	}
	cmd := exec.Command(excel, excelLaunchArgs(path)...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func excelLaunchArgs(path string) []string {
	return []string{"/x", path}
}

func findExcelExecutable() (string, error) {
	for _, candidate := range excelExecutableCandidates() {
		candidate = strings.Trim(strings.TrimSpace(os.ExpandEnv(candidate)), `"`)
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	if path, err := exec.LookPath("EXCEL.EXE"); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("could not locate EXCEL.EXE")
}

func excelExecutableCandidates() []string {
	candidates := make([]string, 0, 8)
	candidates = append(candidates, registryStringCandidates(
		registry.CURRENT_USER,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\excel.exe`,
		"",
	)...)
	candidates = append(candidates, registryStringCandidates(
		registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\excel.exe`,
		"",
	)...)
	for _, value := range registryStringCandidates(
		registry.CLASSES_ROOT,
		`odcfile\shell\Analyze\command`,
		"",
	) {
		if exe := executableFromCommand(value); exe != "" {
			candidates = append(candidates, exe)
		}
	}
	for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
		if strings.TrimSpace(root) == "" {
			continue
		}
		candidates = append(candidates,
			filepath.Join(root, `Microsoft Office\root\Office16\EXCEL.EXE`),
			filepath.Join(root, `Microsoft Office\Office16\EXCEL.EXE`),
		)
	}
	return candidates
}

func registryStringCandidates(root registry.Key, path string, value string) []string {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer key.Close()
	got, _, err := key.GetStringValue(value)
	if err != nil {
		return nil
	}
	if strings.TrimSpace(got) == "" {
		return nil
	}
	return []string{got}
}

func executableFromCommand(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	if strings.HasPrefix(command, `"`) {
		rest := strings.TrimPrefix(command, `"`)
		if end := strings.Index(rest, `"`); end >= 0 {
			return rest[:end]
		}
	}
	lower := strings.ToLower(command)
	if end := strings.Index(lower, ".exe"); end >= 0 {
		return strings.TrimSpace(command[:end+len(".exe")])
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func shellExecuteFile(path string) error {
	file, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	ret, _, callErr := procShellExecuteW.Call(
		0,
		0,
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		1,
	)
	if ret <= 32 {
		return fmt.Errorf("failed to open %s: ShellExecuteW returned %d: %w", path, ret, callErr)
	}
	return nil
}
