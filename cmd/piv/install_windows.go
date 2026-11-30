//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const taskName = "Piv"
const contextMenuLabel = "Analyze in Excel with Piv"
const startupRunKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

func runInstallImpl(opts installOptions) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return runInstallForExe(opts, exe)
}

func runInstallForExe(opts installOptions, exe string) error {
	iconPath, err := writeInstalledIcon()
	if err != nil {
		return err
	}
	if !opts.NoTask {
		if err := registerStartup(exe, opts); err != nil {
			return err
		}
	}
	if !opts.NoMenu {
		if registerModernContextMenu(exe) {
			// The packaged verb also appears in the classic menu, so remove
			// classic registry verbs from this or older installs to avoid a
			// duplicate entry under "Show more options".
			removeClassicContextMenuVerbs()
			fmt.Println("Piv is registered directly in the Windows 11 right-click menu.")
		} else {
			for _, ext := range []string{".csv", ".parquet", ".pq"} {
				if err := registerContextMenuVerb(ext, exe, iconPath, opts); err != nil {
					return err
				}
			}
			fmt.Println("Piv uses the classic Explorer menu; on Windows 11 the action appears under \"Show more options\". Direct placement needs the packaged shell extension (release build) plus Developer Mode or a signed package.")
		}
	}
	switch {
	case opts.NoTask && opts.NoMenu:
		fmt.Println("Piv files installed. Startup task and Explorer context-menu registration were skipped.")
	case opts.NoTask:
		fmt.Println("Piv Explorer integration installed. Startup task was skipped.")
	case opts.NoMenu:
		fmt.Println("Piv startup task installed. Explorer context-menu registration was skipped.")
	default:
		fmt.Println("Piv installed. The tray service will start at next login; run `piv tray` now to start it immediately.")
	}
	return nil
}

func runUninstallImpl() error {
	_ = runCommand("schtasks", "/Delete", "/TN", taskName, "/F")
	_ = runCommand("reg", "delete", startupRunKey, "/v", taskName, "/f")
	removeClassicContextMenuVerbs()
	deregisterModernContextMenu()
	_ = os.Remove(installedIconPath())
	removeDerivedCaches()
	if err := scheduleInstalledBinaryRemoval(); err != nil {
		return err
	}
	fmt.Println("Piv uninstalled. Startup and Explorer integration were removed.")
	return nil
}

// removeDerivedCaches deletes the Parquet/metadata caches Piv generated. Only
// Piv-owned default locations are touched: a user-chosen PIV_CACHE_DIR is left
// alone. The legacy %TEMP%\piv\cache location is cleaned too.
func removeDerivedCaches() {
	if strings.TrimSpace(os.Getenv("PIV_CACHE_DIR")) == "" {
		_ = os.RemoveAll(filepath.Join(pivUserDataDir(), "cache"))
	}
	_ = os.RemoveAll(filepath.Join(os.TempDir(), "piv", "cache"))
}

func removeClassicContextMenuVerbs() {
	for _, ext := range []string{".csv", ".parquet", ".pq"} {
		for _, key := range contextMenuKeys(ext) {
			_ = runCommand("reg", "delete", key, "/f")
		}
	}
}

func registerStartup(exe string, opts installOptions) error {
	trayCommand := fmt.Sprintf("%s tray --host %s --port %d", quoteCmdPath(exe), opts.ServiceHost, opts.ServicePort)
	args := []string{
		"/Create",
		"/TN", taskName,
		"/SC", "ONLOGON",
		"/TR", trayCommand,
		"/RL", "LIMITED",
		"/F",
	}
	if err := runCommand("schtasks", args...); err == nil {
		_ = runCommand("reg", "delete", startupRunKey, "/v", taskName, "/f")
		return nil
	} else if runErr := registerStartupRunValue(trayCommand); runErr != nil {
		return fmt.Errorf("Task Scheduler startup registration failed, and HKCU Run fallback failed: %w\nTask Scheduler error: %v", runErr, err)
	}
	fmt.Println("Piv startup registered through HKCU Run because Task Scheduler was not available.")
	return nil
}

func registerStartupRunValue(command string) error {
	return runCommand("reg", "add", startupRunKey, "/v", taskName, "/t", "REG_SZ", "/d", command, "/f")
}

func registerContextMenuVerb(ext string, exe string, iconPath string, opts installOptions) error {
	command := contextMenuCommand(exe, opts)
	for _, key := range contextMenuKeys(ext) {
		if err := runCommand("reg", "add", key, "/ve", "/d", contextMenuLabel, "/f"); err != nil {
			return err
		}
		if err := runCommand("reg", "add", key, "/v", "MUIVerb", "/d", contextMenuLabel, "/f"); err != nil {
			return err
		}
		if err := runCommand("reg", "add", key, "/v", "Icon", "/d", iconPath, "/f"); err != nil {
			return err
		}
		if err := runCommand("reg", "add", key, "/v", "MultiSelectModel", "/d", "Single", "/f"); err != nil {
			return err
		}
		if err := runCommand("reg", "add", key+"\\command", "/ve", "/d", command, "/f"); err != nil {
			return err
		}
	}
	return nil
}

func contextMenuCommand(exe string, opts installOptions) string {
	return fmt.Sprintf("%s open --host %s --port %d \"%%1\"", quoteCmdPath(exe), opts.ServiceHost, opts.ServicePort)
}

const shellextPackageName = "Piv.Shell"
const shellextMsixName = "piv-shell.msix"

var shellextPackageFiles = []string{"PivShellExt.dll", "AppxManifest.xml", shellextMsixName, "piv-150.png", "piv-44.png"}

// registerModernContextMenu places the Piv verb directly in the Windows 11
// right-click menu by registering the embedded sparse package, whose manifest
// points at the IExplorerCommand DLL beside piv.exe. Registration prefers the
// signed piv-shell.msix produced by the release script (works on end-user
// machines that trust the certificate), then unsigned package registration,
// then a loose manifest registration (Developer Mode). Returns false when no
// path is available (development build without the native DLL, or
// pre-Windows 11), in which case the caller falls back to the classic
// registry verb.
func registerModernContextMenu(exe string) bool {
	dll := shellextDLLBytes()
	if len(dll) == 0 {
		return false
	}
	installDir := filepath.Dir(exe)
	// Release a previous registration first so the DLL file is replaceable.
	deregisterModernContextMenu()
	files := map[string][]byte{"PivShellExt.dll": dll, "piv.ico": pivIconICO}
	for _, name := range []string{"AppxManifest.xml", "piv-150.png", "piv-44.png"} {
		data, err := shellextAssetBytes(name)
		if err != nil {
			fmt.Printf("Piv shell extension asset %s unavailable: %v\n", name, err)
			return false
		}
		files[name] = data
	}
	msix, msixErr := shellextAssetBytes(shellextMsixName)
	if msixErr == nil && len(msix) > 0 {
		files[shellextMsixName] = msix
	}
	for name, data := range files {
		if err := writeFileWithRetry(filepath.Join(installDir, name), data); err != nil {
			fmt.Printf("Piv shell extension write failed for %s: %v\n", name, err)
			return false
		}
	}

	location := escapePowerShellSingleQuoted(installDir)
	attempts := []struct {
		label   string
		command string
	}{}
	if _, ok := files[shellextMsixName]; ok {
		msixPath := escapePowerShellSingleQuoted(filepath.Join(installDir, shellextMsixName))
		attempts = append(attempts,
			struct{ label, command string }{
				"signed package",
				"Add-AppxPackage -Path '" + msixPath + "' -ExternalLocation '" + location + "'",
			},
			struct{ label, command string }{
				"unsigned package",
				"Add-AppxPackage -Path '" + msixPath + "' -ExternalLocation '" + location + "' -AllowUnsigned",
			},
		)
	}
	manifestPath := escapePowerShellSingleQuoted(filepath.Join(installDir, "AppxManifest.xml"))
	attempts = append(attempts, struct{ label, command string }{
		"loose manifest (Developer Mode)",
		"Add-AppxPackage -Register '" + manifestPath + "' -ExternalLocation '" + location + "'",
	})

	var lastErr error
	for _, attempt := range attempts {
		err := runCommand(powershellSystemPath(), "-NoProfile", "-NonInteractive", "-Command", attempt.command)
		if err == nil {
			return true
		}
		lastErr = err
	}
	fmt.Printf("Windows 11 context-menu package registration unavailable: %v\n", lastErr)
	return false
}

func deregisterModernContextMenu() {
	_ = runCommand(
		powershellSystemPath(),
		"-NoProfile", "-NonInteractive", "-Command",
		"Get-AppxPackage -Name '"+shellextPackageName+"' | Remove-AppxPackage",
	)
}

// writeFileWithRetry retries briefly because the COM surrogate can hold the
// previous DLL open for a moment after the package is deregistered.
func writeFileWithRetry(path string, data []byte) error {
	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		lastErr = os.WriteFile(path, data, 0o644)
		if lastErr == nil {
			return nil
		}
	}
	return lastErr
}

func powershellSystemPath() string {
	windowsDir := os.Getenv("SystemRoot")
	if windowsDir == "" {
		windowsDir = os.Getenv("WINDIR")
	}
	if windowsDir == "" {
		windowsDir = `C:\Windows`
	}
	path := filepath.Join(windowsDir, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return "powershell"
}

func escapePowerShellSingleQuoted(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

func contextMenuKeys(ext string) []string {
	return []string{
		`HKCU\Software\Classes\SystemFileAssociations\` + ext + `\shell\PivAnalyze`,
		`HKCU\Software\Classes\` + ext + `\shell\PivAnalyze`,
	}
}

func runCommand(name string, args ...string) error {
	command := windowsSystemCommand(name)
	cmd := exec.Command(command, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v failed: %w\n%s", command, args, err, string(out))
	}
	return nil
}

func windowsSystemCommand(name string) string {
	if strings.ContainsAny(name, `\/`) {
		return name
	}
	exe := name
	if filepath.Ext(exe) == "" {
		exe += ".exe"
	}
	windowsDir := os.Getenv("SystemRoot")
	if windowsDir == "" {
		windowsDir = os.Getenv("WINDIR")
	}
	if windowsDir == "" {
		windowsDir = `C:\Windows`
	}
	systemPath := filepath.Join(windowsDir, "System32", exe)
	if _, err := os.Stat(systemPath); err == nil {
		return systemPath
	}
	return name
}

func writeInstalledIcon() (string, error) {
	path := installedIconPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, pivIconICO, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func installedIconPath() string {
	return filepath.Join(pivUserDataDir(), "piv.ico")
}

func pivUserDataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "Piv")
}

func pivInstallDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "Programs", "Piv")
}

func scheduleInstalledBinaryRemoval() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe = filepath.Clean(exe)
	installDir := filepath.Clean(pivInstallDir())
	if !strings.EqualFold(filepath.Dir(exe), installDir) {
		return nil
	}
	removals := []string{quoteCmdPath(exe)}
	for _, name := range append(append([]string{}, shellextPackageFiles...), "piv.ico") {
		removals = append(removals, quoteCmdPath(filepath.Join(installDir, name)))
	}
	cmdLine := fmt.Sprintf(
		"ping -n 3 127.0.0.1 >NUL & del /F /Q %s 2>NUL & rmdir %s 2>NUL",
		strings.Join(removals, " "),
		quoteCmdPath(installDir),
	)
	cmd := exec.Command(windowsSystemCommand("cmd.exe"), "/C", cmdLine)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func quoteCmdPath(path string) string {
	return `"` + strings.ReplaceAll(path, `"`, "") + `"`
}
